package botmgmt

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// desktopPin is the persisted "who owns this desktop right now" state for one
// user. Without it, a Hub restart forgets that a person is mid-login and the
// next StopDesktopIfIdle kills the browser they are typing into.
type desktopPin struct {
	HeldByBot  string `json:"held_by_bot,omitempty"`
	Awaiting   bool   `json:"awaiting,omitempty"`
	KeyboardBy string `json:"keyboard_by,omitempty"`
	// HoldTurn/KeyboardTurn are the client turns owning the hold and the
	// keyboard pin. They ride along with the pin because a Hub restart
	// otherwise forgets them, and the hand-back answer then cannot name the
	// exact transcript row the person is returning.
	HoldTurn     string `json:"hold_turn,omitempty"`
	KeyboardTurn string `json:"keyboard_turn,omitempty"`
	// AwaitingSince is when the keyboard was handed to the person, RFC3339.
	// Pins written before this field existed have no timestamp; they are
	// read as already-stale so a leftover login prompt cannot deadlock the
	// next task forever.
	AwaitingSince string `json:"awaiting_since,omitempty"`
}

// desktopViewPin keeps one gated noVNC picture servable across a restart. The
// handoff token, origin and expiry ride along so ProxyDesktopHandoff can
// resolve the restored path; bearer is the Docker-side gate token the proxy
// must present.
type desktopViewPin struct {
	Raw    string `json:"raw"`
	Gated  string `json:"gated"`
	Token  string `json:"token"`
	Origin string `json:"origin"`
	Until  string `json:"until"`
	Bearer string `json:"bearer,omitempty"`
}

// desktopStateRecord is the tenant-scoped snapshot stored inside the botmgmt
// record. Usage counters (desktopOpening/desktopOpenInstance) are deliberately
// not persisted: the goroutines that decrement them die with the process, so a
// restored count could never reach zero and would pin the desktop forever.
// Their blind spot after a restart is bounded — a mistimed stop only restarts
// the browser, and desktopd flushes the website login into the profile volume
// on every stop.
type desktopStateRecord struct {
	Pins  map[string]*desktopPin     `json:"pins,omitempty"`
	Views map[string]*desktopViewPin `json:"views,omitempty"`
	// Viewed is when an admin last opened that desktop from the console,
	// as RFC3339. Without it a restart right after a check would forget the
	// hold and the next stop would blank the picture the admin is watching.
	Viewed map[string]string `json:"viewed,omitempty"`
	// Userviewed is the same hold for a user watching or taking over a
	// desktop from their own Bot page.
	Userviewed map[string]string `json:"userviewed,omitempty"`
	// Tasks is the compact record of admitted desktop runs. A finished run
	// stays until the GUI has been given the result, so a client that was
	// offline can pick it up after the process restarts.
	Tasks map[string]*desktopTaskPin `json:"tasks,omitempty"`
	// Queues is each bot's waiting messages (tenant\x00user\x00bot).
	Queues map[string][]*desktopQueueItem `json:"queues,omitempty"`
	// Ask is the sticky conversation window, keyed like desktopAskSession.
	Ask map[string]*desktopAskPin `json:"ask,omitempty"`
	// ServerRunClaims are the finished MaClawSrv runs this Hub claimed
	// without admitting them, keyed like an admit key. The value is the
	// claim time as a unix second. The claim outlives the ack: the admit
	// state of a claimed run is deleted once it is shown, and without the
	// claim the same run would be delivered again.
	ServerRunClaims map[string]int64 `json:"server_run_claims,omitempty"`
}

type desktopAskPin struct {
	Session string `json:"session"`
	At      string `json:"at"`
	Asks    bool   `json:"asks"`
}

// ensureDesktopHydrated restores the persisted desktop state into memory once
// per tenant per process. Callers must hold s.mu. load() does not take s.mu,
// so the read is safe here. A failed read leaves the tenant unhydrated so the
// next call retries — persistDesktopState refuses to write until then.
func (s *Service) ensureDesktopHydrated(tenantID string) {
	if s == nil || s.System == nil {
		return
	}
	if s.desktopHydrated == nil {
		s.desktopHydrated = map[string]bool{}
	}
	if s.desktopHydrated[tenantID] {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var desktopState *desktopStateRecord
	if repo := s.botMgmtRepo(); repo != nil {
		row, found, err := repo.LoadDesktopState(ctx, tenantID)
		if err != nil {
			return
		}
		if found {
			ds, err := desktopRowToRecord(row)
			if err != nil {
				return
			}
			desktopState = ds
			if s.desktopStateVersion == nil {
				s.desktopStateVersion = map[string]int64{}
			}
			s.desktopStateVersion[tenantID] = row.Version
		} else {
			// Fall back to full load once so any legacy system_settings blob is migrated.
			rec, err := s.load(ctx, tenantID)
			if err != nil {
				return
			}
			desktopState = rec.Desktop
			if row2, ok2, err2 := repo.LoadDesktopState(ctx, tenantID); err2 == nil && ok2 {
				if s.desktopStateVersion == nil {
					s.desktopStateVersion = map[string]int64{}
				}
				s.desktopStateVersion[tenantID] = row2.Version
			}
		}
	} else {
		rec, err := s.load(ctx, tenantID)
		if err != nil {
			return
		}
		desktopState = rec.Desktop
	}
	s.desktopHydrated[tenantID] = true
	if desktopState == nil {
		return
	}
	rec := record{Desktop: desktopState}
	now := s.now()
	prefix := desktopTenantPrefix(tenantID)
	for key, pin := range rec.Desktop.Pins {
		if pin == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		if pin.HeldByBot != "" {
			if s.desktopHeld == nil {
				s.desktopHeld = map[string]string{}
			}
			s.desktopHeld[key] = pin.HeldByBot
		}
		if pin.Awaiting {
			if s.desktopAwaiting == nil {
				s.desktopAwaiting = map[string]bool{}
			}
			s.desktopAwaiting[key] = true
			if since, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(pin.AwaitingSince)); parseErr == nil {
				if s.desktopAwaitingSince == nil {
					s.desktopAwaitingSince = map[string]time.Time{}
				}
				s.desktopAwaitingSince[key] = since
			}
		}
		if pin.KeyboardBy != "" {
			if s.desktopKeyboardTaken == nil {
				s.desktopKeyboardTaken = map[string]string{}
			}
			s.desktopKeyboardTaken[key] = pin.KeyboardBy
		}
		if pin.HoldTurn != "" {
			if s.desktopHoldTurn == nil {
				s.desktopHoldTurn = map[string]string{}
			}
			s.desktopHoldTurn[key] = pin.HoldTurn
		}
		if pin.KeyboardTurn != "" {
			if s.desktopKeyboardTurn == nil {
				s.desktopKeyboardTurn = map[string]string{}
			}
			s.desktopKeyboardTurn[key] = pin.KeyboardTurn
		}
	}
	for key, view := range rec.Desktop.Views {
		if view == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		until, err := time.Parse(time.RFC3339, view.Until)
		if err != nil || !now.Before(until) {
			continue
		}
		if s.desktopView == nil {
			s.desktopView = map[string]desktopWatch{}
		}
		s.desktopView[key] = desktopWatch{raw: view.Raw, gated: view.Gated}
		if s.handoff == nil {
			s.handoff = map[string]handoffView{}
		}
		// desktopKey is this view's key, not a field on the pin. Without it a
		// process restart forgets which issued token to retarget when the
		// container's gate bearer changes.
		s.handoff[view.Token] = handoffView{origin: view.Origin, base: handoffBaseFromRaw(view.Raw), until: until, bearer: view.Bearer, desktopKey: key}
	}
	for key, stamp := range rec.Desktop.Viewed {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		last, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			continue
		}
		if s.desktopAdminView == nil {
			s.desktopAdminView = map[string]time.Time{}
		}
		s.desktopAdminView[key] = last
	}
	for key, stamp := range rec.Desktop.Userviewed {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		last, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			continue
		}
		if s.desktopUserView == nil {
			s.desktopUserView = map[string]time.Time{}
		}
		s.desktopUserView[key] = last
	}
	s.restoreDesktopTasks(tenantID, rec.Desktop.Tasks)
	s.restoreDesktopQueues(tenantID, rec.Desktop.Queues)
	s.restoreDesktopAsk(tenantID, rec.Desktop.Ask)
	s.restoreDesktopServerRunClaims(tenantID, rec.Desktop.ServerRunClaims)
}

func (s *Service) restoreDesktopQueues(tenantID string, queues map[string][]*desktopQueueItem) {
	if len(queues) == 0 {
		return
	}
	prefix := desktopTenantPrefix(tenantID)
	now := s.now()
	if s.desktopQueues == nil {
		s.desktopQueues = map[string][]*desktopQueueItem{}
	}
	restored := false
	for key, items := range queues {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		var kept []*desktopQueueItem
		for _, item := range items {
			if item == nil || item.ClientMessageID == "" || !desktopQueuePersistedAlive(item, now) {
				continue
			}
			if item.State == "starting" {
				// The process that was admitting it is gone. The turn key makes
				// replay idempotent, so the durable intent becomes queued again.
				if item.Held {
					item.State = "held"
				} else {
					item.State = "queued"
				}
			}
			kept = append(kept, item)
		}
		if len(kept) > 0 {
			s.desktopQueues[key] = kept
			restored = true
		}
	}
	if restored {
		// The loop is process-local. Without re-arming it here, a queue that
		// survived a Hub restart would wait for some unrelated desktop event
		// before it could drain or expire.
		s.ensureQueueDrainLoop()
	}
}

func (s *Service) restoreDesktopAsk(tenantID string, ask map[string]*desktopAskPin) {
	if len(ask) == 0 {
		return
	}
	prefix := desktopTenantPrefix(tenantID)
	now := s.now()
	if s.desktopAskSession == nil {
		s.desktopAskSession = map[string]desktopAskOwner{}
	}
	for key, pin := range ask {
		if pin == nil || !strings.HasPrefix(key, prefix) || strings.TrimSpace(pin.Session) == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, pin.At)
		if err != nil {
			continue
		}
		window := desktopRecentThreadFor
		if pin.Asks {
			window = desktopAskOwnerFor
		}
		if now.Sub(at) > window {
			continue
		}
		s.desktopAskSession[key] = desktopAskOwner{session: pin.Session, at: at, asks: pin.Asks}
	}
}

// persistDesktopState writes the in-memory desktop pins and views of this
// tenant into the botmgmt record. Callers must hold s.mu. A failed write is
// logged and left to the next mutation; the in-memory state stays authoritative
// until the process exits.
func (s *Service) persistDesktopState(tenantID string) {
	if s == nil || s.System == nil {
		return
	}
	// Never overwrite the persisted pins with a snapshot taken before that
	// state was read: a failed hydration would wipe every user's login pin
	// in this tenant.
	if s.desktopHydrated == nil || !s.desktopHydrated[tenantID] {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	snap := s.desktopStateSnapshot(tenantID)
	if repo := s.botMgmtRepo(); repo != nil {
		row, err := desktopRecordToRow(tenantID, snap)
		if err != nil {
			log.Printf("[botmgmt] desktop state marshal failed: %v", err)
			return
		}
		if s.desktopStateVersion == nil {
			s.desktopStateVersion = map[string]int64{}
		}
		expected := s.desktopStateVersion[tenantID]
		ver, err := repo.SaveDesktopStateCAS(ctx, tenantID, expected, row)
		if err != nil {
			// Refresh version once on CAS conflict (e.g. cleanup write from removeBot).
			if cur, ok, loadErr := repo.LoadDesktopState(ctx, tenantID); loadErr == nil {
				if ok {
					expected = cur.Version
				} else {
					expected = 0
				}
				ver, err = repo.SaveDesktopStateCAS(ctx, tenantID, expected, row)
			}
		}
		if err != nil {
			log.Printf("[botmgmt] desktop state persist failed: %v", err)
			return
		}
		s.desktopStateVersion[tenantID] = ver
		return
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		log.Printf("[botmgmt] desktop state persist skipped: %v", err)
		return
	}
	rec.Desktop = snap
	rec.desktopDirty = true
	if err := s.save(ctx, tenantID, rec); err != nil {
		log.Printf("[botmgmt] desktop state persist failed: %v", err)
	}
}

// desktopStateSnapshot copies the in-memory desktop of one tenant. Callers
// hold s.mu and have already hydrated that tenant. The returned record is
// what persistDesktopState stores.
func (s *Service) desktopStateSnapshot(tenantID string) *desktopStateRecord {
	prefix := desktopTenantPrefix(tenantID)
	now := s.now()
	st := &desktopStateRecord{Pins: map[string]*desktopPin{}, Views: map[string]*desktopViewPin{}}
	awaitingSince := func(key string) string {
		if since, ok := s.desktopAwaitingSince[key]; ok && !since.IsZero() {
			return since.UTC().Format(time.RFC3339)
		}
		return ""
	}
	for key, holder := range s.desktopHeld {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		pin := &desktopPin{HeldByBot: holder, Awaiting: s.desktopAwaiting[key], AwaitingSince: awaitingSince(key)}
		if s.desktopKeyboardTaken[key] != "" {
			pin.KeyboardBy = s.desktopKeyboardTaken[key]
		}
		pin.HoldTurn = s.desktopHoldTurn[key]
		pin.KeyboardTurn = s.desktopKeyboardTurn[key]
		st.Pins[key] = pin
	}
	// Awaiting/keyboard state can exist without a holder (releaseDesktopKeyboard
	// clears the keyboard pin while the holder stays). Catch those keys too.
	for key := range s.desktopAwaiting {
		if _, ok := st.Pins[key]; !ok && strings.HasPrefix(key, prefix) {
			pin := &desktopPin{Awaiting: s.desktopAwaiting[key], AwaitingSince: awaitingSince(key)}
			if s.desktopKeyboardTaken[key] != "" {
				pin.KeyboardBy = s.desktopKeyboardTaken[key]
			}
			pin.HoldTurn = s.desktopHoldTurn[key]
			pin.KeyboardTurn = s.desktopKeyboardTurn[key]
			st.Pins[key] = pin
		}
	}
	for key, watch := range s.desktopView {
		if !strings.HasPrefix(key, prefix) || watch.gated == "" {
			continue
		}
		view, ok := s.handoffTokenForGated(watch.gated)
		if !ok || !now.Before(view.until) {
			continue
		}
		st.Views[key] = &desktopViewPin{
			Raw:    watch.raw,
			Gated:  watch.gated,
			Token:  tokenOfGatedPath(watch.gated),
			Origin: view.origin,
			Until:  view.until.UTC().Format(time.RFC3339),
			Bearer: view.bearer,
		}
	}
	// An admin hold that already expired needs no restoring after a restart.
	for key, last := range s.desktopAdminView {
		if !strings.HasPrefix(key, prefix) || now.Sub(last) >= AdminDesktopViewHold {
			continue
		}
		if st.Viewed == nil {
			st.Viewed = map[string]string{}
		}
		st.Viewed[key] = last.UTC().Format(time.RFC3339)
	}
	// A user view hold expires in minutes, so a restart must not resurrect a
	// stale one and keep the desktop up long after the page closed.
	for key, last := range s.desktopUserView {
		if !strings.HasPrefix(key, prefix) || now.Sub(last) >= UserDesktopViewHold {
			continue
		}
		if st.Userviewed == nil {
			st.Userviewed = map[string]string{}
		}
		st.Userviewed[key] = last.UTC().Format(time.RFC3339)
	}
	if tasks := s.desktopTaskPins(tenantID); len(tasks) > 0 {
		st.Tasks = tasks
	}
	if queues := s.desktopQueuePins(tenantID); len(queues) > 0 {
		st.Queues = queues
	}
	if ask := s.desktopAskPins(tenantID); len(ask) > 0 {
		st.Ask = ask
	}
	if claims := s.desktopServerRunClaimPins(tenantID); len(claims) > 0 {
		st.ServerRunClaims = claims
	}
	return st
}

// handoffTokenForGated finds the handoff entry a gated URL was built from by
// matching on the stored token rather than scanning every entry.
func (s *Service) handoffTokenForGated(gated string) (handoffView, bool) {
	token := tokenOfGatedPath(gated)
	if token == "" {
		return handoffView{}, false
	}
	view, ok := s.handoff[token]
	return view, ok
}

// tokenOfGatedPath extracts the 64-hex token from a Hub handoff path of the
// form /api/v1/desktop-handoff/<token>/...
func tokenOfGatedPath(gated string) string {
	const prefix = "/api/v1/desktop-handoff/"
	parsed := gated
	if idx := strings.IndexByte(parsed, '?'); idx >= 0 {
		parsed = parsed[:idx]
	}
	if !strings.HasPrefix(parsed, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(parsed, prefix)
	token, _, ok := strings.Cut(rest, "/")
	if !ok || !validHandoffToken(token) {
		return ""
	}
	return token
}

func desktopTenantPrefix(tenantID string) string {
	return tenantID + "\x00"
}

// forgetBotRuntimeLocked drops the in-memory desktop queue, attention, admit,
// sticky thread, continuation, and handoff counter for one bot. Callers hold
// s.mu, and must run this after ensureDesktopHydrated so a restore cannot
// put the queue back.
func (s *Service) forgetBotRuntimeLocked(tenantID, owner string, bot Bot) {
	if s == nil {
		return
	}
	id := strings.TrimSpace(bot.ID)
	owner = strings.TrimSpace(owner)
	if id == "" {
		return
	}
	delete(s.desktopQueues, desktopQueueKey(tenantID, owner, id))
	s.forgetDesktopAttentionLocked(tenantID, owner, id)
	prefix := desktopAdmitKey(tenantID, owner, id, "")
	for key := range s.desktopAskSession {
		if strings.HasPrefix(key, prefix) {
			delete(s.desktopAskSession, key)
		}
	}
	for key := range s.desktopAdmits {
		if strings.HasPrefix(key, prefix) {
			delete(s.desktopAdmits, key)
		}
	}
	delete(s.desktopContinues, desktopContinueBotKey(tenantID, owner, id))
	// A drain that already popped this bot's item is outside the lock.
	// Drop the starting slot, and move the epoch so that drain cannot
	// write the item back onto the queue.
	queueKey := desktopQueueKey(tenantID, owner, id)
	if s.desktopQueueEpoch == nil {
		s.desktopQueueEpoch = map[string]uint64{}
	}
	s.desktopQueueEpoch[queueKey]++
	if s.desktopQueueClosed == nil {
		s.desktopQueueClosed = map[string]struct{}{}
	}
	s.desktopQueueClosed[queueKey] = struct{}{}
	startPrefix := queueKey + "\x01"
	for key := range s.desktopStarting {
		if strings.HasPrefix(key, startPrefix) {
			delete(s.desktopStarting, key)
		}
	}
	if s.desktopHandoffSeq != nil {
		dUser := desktopUserForBot(owner, bot)
		delete(s.desktopHandoffSeq, desktopHandoffSeqKey(tenantID, dUser, id))
		if dUser != owner {
			delete(s.desktopHandoffSeq, desktopHandoffSeqKey(tenantID, owner, id))
		}
	}
}

// botRuntimeClosed is botRuntimeClosedLocked for callers that do not hold s.mu.
func (s *Service) botRuntimeClosed(tenantID, userID, botID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.botRuntimeClosedLocked(tenantID, userID, botID)
}

// botRuntimeClosedLocked reports that this bot was removed and its queue
// has not been opened for a new bot with the same id. Callers hold s.mu.
// userID may be the owner or an isolated desktop user; the close is stored
// on the owner. A later admit, hold, or keyboard write must see this and
// leave the desktop alone, or the deleted bot's turn puts itself back.
func (s *Service) botRuntimeClosedLocked(tenantID, userID, botID string) bool {
	if s == nil || len(s.desktopQueueClosed) == 0 {
		return false
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return false
	}
	userID = strings.TrimSpace(userID)
	if _, ok := s.desktopQueueClosed[desktopQueueKey(tenantID, userID, botID)]; ok {
		return true
	}
	owner, _ := desktop.SplitDesktopUser(userID)
	if owner == "" || owner == userID {
		return false
	}
	_, ok := s.desktopQueueClosed[desktopQueueKey(tenantID, owner, botID)]
	return ok
}

// dropPersistedBotDesktop removes this bot's queue, sticky thread, and
// admitted-run pins from the record that is about to be saved. The desktop
// hold is a different key (the desktop user, not always the owner) and is
// removed by dropPersistedDesktopHold.
func dropPersistedBotDesktop(rec *record, tenantID, owner, botID string) {
	if rec == nil || rec.Desktop == nil {
		return
	}
	rec.desktopDirty = true
	botID = strings.TrimSpace(botID)
	owner = strings.TrimSpace(owner)
	delete(rec.Desktop.Queues, desktopQueueKey(tenantID, owner, botID))
	prefix := desktopAdmitKey(tenantID, owner, botID, "")
	for key := range rec.Desktop.Ask {
		if strings.HasPrefix(key, prefix) {
			delete(rec.Desktop.Ask, key)
		}
	}
	for key := range rec.Desktop.Tasks {
		if strings.HasPrefix(key, prefix) {
			delete(rec.Desktop.Tasks, key)
		}
	}
}

// dropPersistedDesktopHold removes the pin and the picture for one desktop
// user. Call it only when the bot being removed is the one holding that
// desktop, so an isolated bot does not clear the owner's shared screen.
func dropPersistedDesktopHold(rec *record, viewKey string) {
	if rec == nil || rec.Desktop == nil || viewKey == "" {
		return
	}
	rec.desktopDirty = true
	delete(rec.Desktop.Pins, viewKey)
	delete(rec.Desktop.Views, viewKey)
}

// clearPersistedKeyboardBy drops a deleted bot's name from a desktop pin it
// does not own. The other bot's hold stays. A restart then does not hand
// the keyboard back to an id that is already gone.
func clearPersistedKeyboardBy(rec *record, viewKey, botID string) {
	if rec == nil || rec.Desktop == nil {
		return
	}
	pin := rec.Desktop.Pins[viewKey]
	botID = strings.TrimSpace(botID)
	if pin == nil || strings.TrimSpace(pin.KeyboardBy) != botID || botID == "" {
		return
	}
	rec.desktopDirty = true
	pin.KeyboardBy = ""
}

func (s *Service) desktopQueuePins(tenantID string) map[string][]*desktopQueueItem {
	prefix := desktopTenantPrefix(tenantID)
	now := s.now()
	out := map[string][]*desktopQueueItem{}
	for key, items := range s.desktopQueues {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		var kept []*desktopQueueItem
		for _, item := range items {
			if item == nil || !desktopQueuePersistedAlive(item, now) {
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) > 0 {
			out[key] = kept
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (s *Service) desktopAskPins(tenantID string) map[string]*desktopAskPin {
	prefix := desktopTenantPrefix(tenantID)
	now := s.now()
	out := map[string]*desktopAskPin{}
	for key, owner := range s.desktopAskSession {
		if !strings.HasPrefix(key, prefix) || strings.TrimSpace(owner.session) == "" {
			continue
		}
		window := desktopRecentThreadFor
		if owner.asks {
			window = desktopAskOwnerFor
		}
		if now.Sub(owner.at) > window {
			continue
		}
		out[key] = &desktopAskPin{Session: owner.session, At: owner.at.UTC().Format(time.RFC3339), Asks: owner.asks}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
