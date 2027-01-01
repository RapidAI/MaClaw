package botmgmt

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// A finished MaClawSrv run this Hub never admitted still has a result, and
// nobody is reading it. When such a turn ended by asking the person to take
// over the desktop, that question exists nowhere else: no admit state ever
// carried it, so the reply never reached a transcript and no takeover button
// could appear.
//
// This file looks for those runs and gives them the same admit state an
// admitted run has, so the ordinary delivery and ack path carries them. It is
// a repair path, not a second delivery mechanism: a claimed run becomes a
// normal desktop task, is delivered once, and is retired by its ack.

const (
	// desktopServerRunProbeGap is the shortest time between two probes for
	// the same tenant and user. Clients poll deliveries often; a probe per
	// poll would turn every poll into MaClawSrv traffic.
	desktopServerRunProbeGap = 15 * time.Second
	// desktopServerRunProbeBudget bounds the whole probe. A slow or stuck
	// srv must not hold the delivery list hostage.
	desktopServerRunProbeBudget = 8 * time.Second
	// desktopServerRunRecent is how old a finished run may be to still be
	// claimed. An older run belongs to a conversation that is over.
	desktopServerRunRecent = 2 * time.Hour
	// desktopServerRunListLimit is how many runs one instance read returns.
	desktopServerRunListLimit = 50
	// desktopServerRunClaimCap is how many runs one probe may claim per
	// instance. The probe repairs a gap, it does not drain a backlog.
	desktopServerRunClaimCap = 8
	// desktopServerRunClaimKeep is how long a claim is remembered. The
	// admit state of a claimed run is deleted once it is acked, so this
	// ledger is what keeps the same run from being delivered twice.
	desktopServerRunClaimKeep = 7 * 24 * time.Hour
)

// desktopServerRunTerminalStatuses are the MaClawSrv run statuses a finished
// turn can have. MaClawSrv's parseRunStatus accepts exactly running,
// succeeded, paused, failed and cancelled; the rest of this list is what
// desktopRunTerminal treats as finished.
var desktopServerRunTerminalStatuses = []string{"succeeded", "failed", "cancelled", "paused"}

// desktopServerRunRow is one row of MaClawSrv's run list.
type desktopServerRunRow struct {
	ID          string            `json:"id"`
	Status      string            `json:"status"`
	SessionID   string            `json:"session_id"`
	StartedAt   time.Time         `json:"started_at"`
	CompletedAt *time.Time        `json:"completed_at"`
	Metadata    map[string]string `json:"metadata"`
}

// desktopServerRuns lists one instance's runs from MaClawSrv. An empty status
// asks for every run; MaClawSrv filters by one status at a time.
func (s *Service) desktopServerRuns(ctx context.Context, tenantID, userID, instanceID, nodeID, status string) ([]desktopServerRunRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, nodeID)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	if status = strings.TrimSpace(status); status != "" {
		query.Set("status", status)
	}
	query.Set("limit", strconv.Itoa(desktopServerRunListLimit))
	var out struct {
		Items []desktopServerRunRow `json:"items"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs?" + query.Encode()
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// reconcileUnadmittedDesktopRuns gives a finished MaClawSrv run this Hub
// never admitted an admit state, so the ordinary delivery path can carry its
// result to a client. It never fails the caller: an unreachable, slow or
// failing srv only means the known deliveries are returned without the new
// ones.
func (s *Service) reconcileUnadmittedDesktopRuns(ctx context.Context, tenantID, userID string, rec record) {
	if s == nil {
		return
	}
	tenantID = strings.TrimSpace(tenantID)
	userID = strings.TrimSpace(userID)
	if tenantID == "" || userID == "" {
		return
	}
	if !s.desktopServerRunProbeDue(tenantID, userID) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, desktopServerRunProbeBudget)
	defer cancel()
	for _, bot := range rec.Bots {
		if bot.OwnerUserID != userID {
			continue
		}
		instanceID := strings.TrimSpace(bot.InstanceID)
		if instanceID == "" {
			continue
		}
		s.reconcileUnadmittedDesktopRunsOfBot(ctx, tenantID, userID, bot.ID, instanceID, bot.NodeID)
	}
}

// desktopServerRunProbeDue reports whether this Hub may probe MaClawSrv again
// for this tenant and user, and records the probe when it may. The stamp is
// taken before the probe runs, so a slow srv cannot make every poll probe.
func (s *Service) desktopServerRunProbeDue(tenantID, userID string) bool {
	if s == nil {
		return false
	}
	key := tenantID + "\x00" + userID
	now := s.now()
	s.desktopReconcileMu.Lock()
	defer s.desktopReconcileMu.Unlock()
	if s.desktopReconcileAt == nil {
		s.desktopReconcileAt = map[string]time.Time{}
	}
	if last, ok := s.desktopReconcileAt[key]; ok && now.Sub(last) < desktopServerRunProbeGap {
		return false
	}
	s.desktopReconcileAt[key] = now
	return true
}

// reconcileUnadmittedDesktopRunsOfBot claims the finished runs of one bot's
// instance that this Hub never admitted.
func (s *Service) reconcileUnadmittedDesktopRunsOfBot(ctx context.Context, tenantID, userID, botID, instanceID, nodeID string) {
	rows, err := s.desktopServerRuns(ctx, tenantID, userID, instanceID, nodeID, "")
	if err != nil {
		return
	}
	now := s.now()
	candidates := make([]desktopServerRunRow, 0, len(rows))
	for _, row := range rows {
		if s.desktopServerRunIsCandidate(tenantID, userID, botID, instanceID, row, now) {
			candidates = append(candidates, row)
		}
	}
	// A busy instance can fill a whole page with running turns. Ask the
	// finished statuses directly then, so an older finished run is not
	// hidden behind them.
	if len(candidates) == 0 && len(rows) >= desktopServerRunListLimit {
		for _, status := range desktopServerRunTerminalStatuses {
			more, err := s.desktopServerRuns(ctx, tenantID, userID, instanceID, nodeID, status)
			if err != nil {
				return
			}
			for _, row := range more {
				if s.desktopServerRunIsCandidate(tenantID, userID, botID, instanceID, row, now) {
					candidates = append(candidates, row)
				}
			}
		}
	}
	read := 0
	for _, row := range candidates {
		if read >= desktopServerRunClaimCap {
			break
		}
		read++
		view, err := s.readDesktopRunFromSrv(ctx, tenantID, userID, botID, instanceID, row.ID)
		if err != nil {
			continue
		}
		s.claimUnadmittedDesktopRun(tenantID, userID, botID, instanceID, row, view)
	}
}

// desktopServerRunIsCandidate reports whether one finished run may be
// claimed: it ended, it is recent, it belongs to this bot, and this Hub has
// neither an admit state nor a claim for it.
func (s *Service) desktopServerRunIsCandidate(tenantID, userID, botID, instanceID string, row desktopServerRunRow, now time.Time) bool {
	id := strings.TrimSpace(row.ID)
	if id == "" || !desktopRunTerminal(row.Status) {
		return false
	}
	// A run without a start time cannot be placed in time. It is not recent
	// enough to be claimed.
	if row.StartedAt.IsZero() {
		return false
	}
	if now.Sub(row.StartedAt) > desktopServerRunRecent {
		return false
	}
	if !desktopServerRunBelongsToBot(row.Metadata, botID, instanceID) {
		return false
	}
	return !s.desktopServerRunKnown(tenantID, userID, id)
}

// desktopServerRunBelongsToBot reports whether a run of this instance belongs
// to this bot. MaClawSrv records the owner in the run metadata; a run owned
// by another bot is never claimed here.
func desktopServerRunBelongsToBot(meta map[string]string, botID, instanceID string) bool {
	owner := strings.TrimSpace(meta["bot_id"])
	if owner == "" {
		return true
	}
	return owner == strings.TrimSpace(botID) || owner == strings.TrimSpace(instanceID)
}

// desktopServerRunKnown reports whether this Hub already knows the run: it
// has an admit state for it, or it claimed it before. A delivered run counts
// as known, so it is never delivered again.
func (s *Service) desktopServerRunKnown(tenantID, userID, runID string) bool {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	prefix := desktopTenantPrefix(tenantID) + strings.TrimSpace(userID) + "\x00"
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		id := strings.TrimSpace(state.runID)
		state.mu.Unlock()
		if id == runID {
			return true
		}
	}
	for key := range s.desktopServerRunClaims {
		if strings.HasSuffix(key, "\x00"+runID) && strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// claimUnadmittedDesktopRun gives one finished run the admit state an
// admitted run has, so the ordinary delivery path carries it. An existing
// state is never overwritten.
func (s *Service) claimUnadmittedDesktopRun(tenantID, userID, botID, instanceID string, row desktopServerRunRow, view desktopRunView) {
	runID := strings.TrimSpace(view.ID)
	if runID == "" {
		runID = strings.TrimSpace(row.ID)
	}
	if runID == "" || !desktopRunTerminal(view.Status) {
		return
	}
	if !desktopServerRunBelongsToBot(view.Metadata, botID, instanceID) {
		return
	}
	if !desktopServerRunVisible(view) {
		return
	}
	reply := desktopServerRunReply(view)
	if strings.TrimSpace(reply.Text) == "" && strings.TrimSpace(reply.SendToUser) == "" {
		return
	}
	key := desktopAdmitKey(tenantID, userID, botID, runID)
	clientMessageID := desktopServerRunClientMessageID(row.Metadata, view.Message.Metadata, view.Metadata)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	if _, exists := s.desktopAdmits[key]; exists {
		return
	}
	if s.desktopServerRunClaims == nil {
		s.desktopServerRunClaims = map[string]time.Time{}
	}
	// Hub-started turns (xdel-, xroom-, xwake-, xcollab-) belong to group
	// rooms or internal mailboxes, never the 1:1 human chat. Record the claim
	// so reconcile never re-fetches this run, without creating an undelivered
	// pending-delivery entry.
	if hubStartedTurn(clientMessageID) {
		s.desktopServerRunClaims[key] = s.now()
		s.pruneDesktopServerRunClaimsLocked(tenantID)
		s.persistDesktopState(tenantID)
		return
	}
	if s.desktopAdmits == nil {
		s.desktopAdmits = map[string]*desktopAdmitState{}
	}
	started := row.StartedAt
	if started.IsZero() {
		started = s.now()
	}
	state := &desktopAdmitState{
		task:            clipDesktopRunes(desktopServerRunTask(row, view), 500),
		status:          strings.TrimSpace(view.Status),
		userID:          strings.TrimSpace(userID),
		botID:           strings.TrimSpace(botID),
		runID:           runID,
		instanceID:      strings.TrimSpace(instanceID),
		clientMessageID: clientMessageID,
		started:         started,
		finished:        s.now(),
		done:            true,
		delivered:       false,
		reply:           reply,
		session:         desktopServerRunSession(botID, row.SessionID),
		continuation:    desktopServerRunContinuation(row.Metadata, view.Metadata),
		controlInput:    desktopServerRunControlInput(row.Metadata, view.Metadata),
		// The view carried the attachments already; there is nothing left
		// to read back from MaClawSrv for this run.
		mediaFetched: true,
	}
	if errText := strings.TrimSpace(view.Error); errText != "" {
		state.err = taskStatusError(clipDesktopRunes(errText, 500))
	}
	s.desktopAdmits[key] = state
	s.desktopServerRunClaims[key] = s.now()
	s.pruneDesktopServerRunClaimsLocked(tenantID)
	s.persistDesktopState(tenantID)
}

// desktopServerRunVisible reports whether the run said something a person can
// read: a reply with content, or a mark that the person has to take over.
func desktopServerRunVisible(view desktopRunView) bool {
	if strings.TrimSpace(view.Message.Content) != "" {
		return true
	}
	if view.DesktopHandoff || strings.TrimSpace(view.AttentionReason) != "" {
		return true
	}
	return desktopAskUserTakeover(desktopSettleMeta(view.Message.Metadata, view.Metadata))
}

// desktopServerRunReply is the reply of a run this Hub never admitted: the
// sentence the run spoke, the ask it made, and the structured takeover bit
// the client trusts instead of guessing from the wording.
func desktopServerRunReply(view desktopRunView) Reply {
	meta := desktopSettleMeta(view.Message.Metadata, view.Metadata)
	text := strings.TrimSpace(view.Message.Content)
	send := strings.TrimSpace(meta["send_to_user"])
	if send == "" {
		send = text
	}
	reply := Reply{
		Text:               text,
		SendToUser:         send,
		Handoff:            view.DesktopHandoff,
		AttentionReason:    strings.TrimSpace(view.AttentionReason),
		AskUserInputType:   strings.TrimSpace(meta["ask_user_input_type"]),
		AskUserSecretName:  strings.TrimSpace(meta["ask_user_secret_name"]),
		AskUserQuestion:    strings.TrimSpace(meta["ask_user_question"]),
		AskUserOptionsJSON: strings.TrimSpace(meta["ask_user_options_json"]),
		AskUserTakeover:    desktopAskUserTakeover(meta),
		TaskOutcome:        desktopTaskOutcome(meta[desktopTaskOutcomeKey]),
	}
	reply.Images = replyImages(view.Message.Attachments)
	reply.Files = replyFiles(view.Message.Attachments)
	return reply.PersonFacing()
}

// desktopServerRunTask is the request the run worked on, when MaClawSrv
// recorded one.
func desktopServerRunTask(row desktopServerRunRow, view desktopRunView) string {
	for _, meta := range []map[string]string{row.Metadata, view.Metadata} {
		if task := desktopServerRunTaskMeta(meta); task != "" {
			return task
		}
	}
	return ""
}

// desktopServerRunClientMessageID returns the structured client_message_id
// recorded on the run or its assistant message, if any.
func desktopServerRunClientMessageID(meta ...map[string]string) string {
	for _, m := range meta {
		if m == nil {
			continue
		}
		if id := strings.TrimSpace(m["client_message_id"]); id != "" {
			return id
		}
	}
	return ""
}

// desktopServerRunTaskMeta is the name MaClawSrv gave the run. The run keeps
// the short line the task list shows, so a Hub that rebuilds an entry can
// name it too. A rebuilt entry without a name cannot be matched by a status
// question, and the answer falls back to the run id (2026-12-07, Bot 9).
func desktopServerRunTaskMeta(meta map[string]string) string {
	if meta == nil {
		return ""
	}
	return strings.TrimSpace(meta["bot_task"])
}

// desktopServerRunSession is the conversation the result belongs to. The
// bot's main conversation is the bot id and a thread of this bot keeps its
// own name. A session of another conversation is not used: the result would
// land in a thread the person is not looking at.
func desktopServerRunSession(botID, sessionID string) string {
	botID = strings.TrimSpace(botID)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return botID
	}
	if sessionID == botID || strings.HasPrefix(sessionID, botID+"#") {
		return sessionID
	}
	return botID
}

// desktopServerRunContinuation reports whether the run was a hand-back or a
// resume turn, so its task is control text rather than the person's request.
// Machine-injected instructions are NOT folded in here: a continuation is
// named "刚才交还的那件" in status answers, which nothing machine-driven is.
// They carry their own mark (desktopServerRunControlInput) instead.
func desktopServerRunContinuation(meta ...map[string]string) bool {
	for _, m := range meta {
		if m == nil {
			continue
		}
		for _, key := range []string{"continuation", "desktop_continuation"} {
			switch strings.ToLower(strings.TrimSpace(m[key])) {
			case "1", "true", "yes":
				return true
			}
		}
	}
	return false
}

// desktopServerRunControlInput reports whether the run's input was a
// machine-injected instruction (the long-job outcome brief, the watch sweep,
// the self-continuation) rather than something a person or a teammate bot
// said. The delivery still carries the run's short label as its task, but the
// client must not quote the input as if the person had asked it.
//
// A machine-written round is machine input too. Nobody typed its task into
// the chat: the engine wrote it. A timer's own round carries the action the
// schedule was created with — on a bot that drives its own computer the
// action holds the ssh line, the key path and the working directory
// (2026-12-05, 小模型训练: 「登录 macmini（ssh znsoft@home.rapidai.tech 端口 99，
// 密钥 ~/.ssh/id_ed25519）」 stood above every scheduled reply). A commitment
// recovery round carries the engine's own brief. The label still belongs in
// the task list, which is where the person reads what the machine is doing;
// it must not be quoted back as their request.
func desktopServerRunControlInput(meta ...map[string]string) bool {
	for _, m := range meta {
		if m == nil {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(m["control_input"])) {
		case "1", "true", "yes":
			return true
		}
		if desktopServerRunMachineOrigin(m["bot_origin"]) {
			return true
		}
	}
	return false
}

// desktopServerRunMachineOrigin reports whether a machine wrote the input for
// this origin. "answer" is not one: that round carries the person's own
// answer to a waiting commitment, so its task really is theirs.
func desktopServerRunMachineOrigin(origin string) bool {
	switch strings.ToLower(strings.TrimSpace(origin)) {
	case "schedule", "recovery":
		return true
	}
	return false
}

// desktopServerRunClaimPins snapshots the claims of one tenant. Callers
// hold s.mu.
func (s *Service) desktopServerRunClaimPins(tenantID string) map[string]int64 {
	if s == nil || len(s.desktopServerRunClaims) == 0 {
		return nil
	}
	prefix := desktopTenantPrefix(tenantID)
	out := map[string]int64{}
	for key, at := range s.desktopServerRunClaims {
		if !strings.HasPrefix(key, prefix) || at.IsZero() {
			continue
		}
		out[key] = at.Unix()
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// restoreDesktopServerRunClaims puts the claimed runs back after a restart,
// so a run that was already shown is not claimed and delivered again.
// Callers hold s.mu.
func (s *Service) restoreDesktopServerRunClaims(tenantID string, claims map[string]int64) {
	if s == nil || len(claims) == 0 {
		return
	}
	prefix := desktopTenantPrefix(tenantID)
	if s.desktopServerRunClaims == nil {
		s.desktopServerRunClaims = map[string]time.Time{}
	}
	for key, stamp := range claims {
		if !strings.HasPrefix(key, prefix) || stamp <= 0 {
			continue
		}
		s.desktopServerRunClaims[key] = time.Unix(stamp, 0).UTC()
	}
}

// pruneDesktopServerRunClaimsLocked drops claims that are older than the
// keep window. Callers hold s.mu.
func (s *Service) pruneDesktopServerRunClaimsLocked(tenantID string) {
	if len(s.desktopServerRunClaims) == 0 {
		return
	}
	now := s.now()
	for key, at := range s.desktopServerRunClaims {
		if now.Sub(at) > desktopServerRunClaimKeep {
			delete(s.desktopServerRunClaims, key)
		}
	}
}
