package botmgmt

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	adminBotTasksDefaultPageSize  = 20
	adminBotTasksMaxPageSize      = 100
	adminBotTasksFetchLimit       = 500
	adminBotTasksMsgBackfillPar   = 4
	adminRestartNoticeContinue    = "服务刚重启，这项任务接着做。"
)

// AdminBotTask is one task item shown in the Hub admin MBot tasks dialog.
// Status is normalized to one of: running, queued, waiting, paused,
// incomplete, completed, failed, cancelled.
type AdminBotTask struct {
	ID           string     `json:"id"`
	RunID        string     `json:"run_id,omitempty"`
	CommitmentID string     `json:"commitment_id,omitempty"`
	BotID        string     `json:"bot_id"`
	Title        string     `json:"title"`
	Status       string     `json:"status"`
	Outcome      string     `json:"outcome,omitempty"`
	Source       string     `json:"source"`
	Summary      string     `json:"summary,omitempty"`
	Error        string     `json:"error,omitempty"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	UpdatedAt    *time.Time `json:"updated_at,omitempty"`
	DurationMs   int64      `json:"duration_ms,omitempty"`
}

// AdminBotTaskList is a paginated view of one MBot's ongoing and historical tasks.
type AdminBotTaskList struct {
	BotID       string         `json:"bot_id"`
	BotName     string         `json:"bot_name"`
	OwnerUserID string         `json:"owner_user_id"`
	Items       []AdminBotTask `json:"items"`
	Total       int            `json:"total"`
	Page        int            `json:"page"`
	PageSize    int            `json:"page_size"`
	TotalPages  int            `json:"total_pages"`
	Degraded    bool           `json:"degraded,omitempty"`
	Warning     string         `json:"warning,omitempty"`
}

type adminSrvRunRow struct {
	ID             string            `json:"id"`
	SessionID      string            `json:"session_id,omitempty"`
	UserMessageID  string            `json:"user_message_id,omitempty"`
	Status         string            `json:"status"`
	Error          string            `json:"error,omitempty"`
	ResponseSource string            `json:"response_source,omitempty"`
	WaitingForUser bool              `json:"waiting_for_user,omitempty"`
	Paused         bool              `json:"paused,omitempty"`
	DurationMs     int64             `json:"duration_ms,omitempty"`
	StartedAt      time.Time         `json:"started_at"`
	CompletedAt    *time.Time        `json:"completed_at,omitempty"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

type adminSrvMessageRow struct {
	ID       string            `json:"id"`
	Role     string            `json:"role"`
	Content  string            `json:"content"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

type adminRunMsgRef struct {
	sessionID string
	messageID string
}

// backfillAdminTaskTitles is a fallback for older MaClawSrv builds that only
// backfill bot_task on running runs: load user messages once per session (with
// bounded concurrency) for paged items that still have no descriptive title.
func (s *Service) backfillAdminTaskTitles(ctx context.Context, tenantID string, bot Bot, instanceID string, paged []AdminBotTask, msgRefByRun map[string]adminRunMsgRef) {
	if instanceID == "" || len(msgRefByRun) == 0 || len(paged) == 0 {
		return
	}
	needSessions := map[string]bool{}
	for _, item := range paged {
		if !adminTaskNeedsTitle(item) {
			continue
		}
		if ref, ok := msgRefByRun[item.RunID]; ok && ref.sessionID != "" {
			needSessions[ref.sessionID] = true
		}
	}
	if len(needSessions) == 0 {
		return
	}
	msgsBySession := make(map[string]map[string]adminSrvMessageRow, len(needSessions))
	sem := make(chan struct{}, adminBotTasksMsgBackfillPar)
	var (
		msgMu sync.Mutex
		msgWG sync.WaitGroup
	)
	for sid := range needSessions {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		msgWG.Add(1)
		sem <- struct{}{}
		go func(sessionID string) {
			defer msgWG.Done()
			defer func() { <-sem }()
			if msgs, merr := s.srvSessionUserMessages(ctx, tenantID, bot.OwnerUserID, instanceID, sessionID, bot.NodeID); merr == nil {
				msgMu.Lock()
				msgsBySession[sessionID] = msgs
				msgMu.Unlock()
			}
		}(sid)
	}
	msgWG.Wait()
	for i := range paged {
		item := &paged[i]
		if !adminTaskNeedsTitle(*item) {
			continue
		}
		ref, ok := msgRefByRun[item.RunID]
		if !ok {
			continue
		}
		msg, ok := msgsBySession[ref.sessionID][ref.messageID]
		if !ok {
			continue
		}
		if title := adminTaskTitleFromMessage(msg); title != "" {
			item.Title = title
		}
	}
}

func (s *Service) srvSessionUserMessages(ctx context.Context, tenantID, userID, instanceID, sessionID, nodeID string) (map[string]adminSrvMessageRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, nodeID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []adminSrvMessageRow `json:"items"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) +
		"/sessions/" + url.PathEscape(sessionID) +
		"/messages?role=user&limit=" + strconv.Itoa(adminBotTasksFetchLimit)
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	byID := make(map[string]adminSrvMessageRow, len(out.Items))
	for _, msg := range out.Items {
		if id := strings.TrimSpace(msg.ID); id != "" {
			byID[id] = msg
		}
	}
	return byID, nil
}

func adminTaskNeedsTitle(item AdminBotTask) bool {
	if item.RunID == "" {
		return false
	}
	t := strings.TrimSpace(item.Title)
	return t == "" || t == item.RunID || t == item.ID || t == adminRestartNoticeContinue
}

func adminTaskTitleFromMessage(msg adminSrvMessageRow) string {
	if msg.Metadata != nil {
		if t := desktopTaskBody(strings.TrimSpace(msg.Metadata["bot_task"])); t != "" && t != adminRestartNoticeContinue {
			return clipDesktopRunes(strings.Join(strings.Fields(t), " "), 160)
		}
		if desktopServerRunControlInput(msg.Metadata) {
			return ""
		}
		switch strings.ToLower(strings.TrimSpace(msg.Metadata["desktop_continuation"])) {
		case "1", "true", "yes":
			return ""
		}
	}
	body := desktopTaskBody(msg.Content)
	if strings.HasPrefix(body, "这一轮是例行检查") {
		if i := strings.Index(body, "\n"); i >= 0 {
			body = strings.TrimSpace(body[i+1:])
		}
	}
	body = strings.Join(strings.Fields(body), " ")
	if body == "" || body == adminRestartNoticeContinue {
		return ""
	}
	return clipDesktopRunes(body, 160)
}

func normalizeAdminTaskStatus(raw, waitReason string, waitingForUser, paused bool) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	w := strings.ToLower(strings.TrimSpace(waitReason))
	switch s {
	case "running", "in_progress", "verifying":
		if paused {
			return "paused"
		}
		if waitingForUser {
			return "waiting"
		}
		return "running"
	case "queued", "held", "pending", "open":
		return "queued"
	case "paused":
		return "paused"
	case "incomplete":
		return "incomplete"
	case "waiting", "waiting_for_user":
		switch w {
		case "user_pause":
			return "paused"
		case "user_input", "manual_review", "":
			return "waiting"
		default:
			return "running"
		}
	case "succeeded", "completed", "done", "finished":
		return "completed"
	case "failed", "error":
		return "failed"
	case "cancelled", "canceled", "closed":
		return "cancelled"
	default:
		if paused {
			return "paused"
		}
		if waitingForUser {
			return "waiting"
		}
		return "queued"
	}
}

// normalizeAdminRunStatus maps a MaClawSrv run row into an admin task status.
// In agentservice, RunStatusPaused ("paused") is a terminal run that finished
// execution without reaching verified completion (e.g. unverified, blocked,
// partial, or ask_user). Only a still-active run paused by the user stays in
// the active "paused" bucket; terminal paused runs are classified as
// "incomplete" so they sort with historical records instead of pinning above
// completed tasks as if they were still in progress.
func normalizeAdminRunStatus(run adminSrvRunRow, livePaused bool) string {
	s := strings.ToLower(strings.TrimSpace(run.Status))
	if s == "paused" {
		if (run.CompletedAt == nil || run.CompletedAt.IsZero()) && livePaused {
			return "paused"
		}
		return "incomplete"
	}
	return normalizeAdminTaskStatus(run.Status, "", run.WaitingForUser, livePaused)
}

func adminRunOutcomeCode(run adminSrvRunRow, status string) string {
	meta := run.Metadata
	outcome := strings.ToLower(strings.TrimSpace(meta["task_outcome"]))
	next := strings.ToLower(strings.TrimSpace(meta["outcome_next"]))
	askUser := strings.EqualFold(strings.TrimSpace(run.ResponseSource), "ask_user")

	switch outcome {
	case "blocked":
		if next == "improve" {
			return "blocked_retry"
		}
		return "blocked"
	case "awaiting_user", "unverified", "partial", "not_submitted", "unconfirmed":
		return outcome
	}
	if askUser && status == "incomplete" {
		return "awaiting_user"
	}
	return ""
}

// adminRunOutcomeSummary returns only concrete run-specific detail (such as an
// unblock hint or unverified reason), leaving generic status copy to the
// localized frontend and avoiding shadowing a commitment's open_question.
func adminRunOutcomeSummary(run adminSrvRunRow, status string) string {
	meta := run.Metadata
	outcome := strings.ToLower(strings.TrimSpace(meta["task_outcome"]))
	unblock := strings.TrimSpace(meta["outcome_unblock"])
	next := strings.ToLower(strings.TrimSpace(meta["outcome_next"]))
	unverifiedReason := strings.TrimSpace(meta["commitment_unverified_reason"])

	if outcome == "blocked" && next == "improve" {
		return ""
	}
	if unblock != "" && unblock != "我换一种做法再试" {
		return unblock
	}
	if outcome == "unverified" && unverifiedReason != "" {
		return unverifiedReason
	}
	return ""
}

func adminTaskStatusRank(status string) int {
	switch status {
	case "running":
		return 0
	case "waiting":
		return 1
	case "paused":
		return 2
	case "queued":
		return 3
	case "failed":
		return 4
	case "incomplete":
		return 5
	case "completed":
		return 6
	case "cancelled":
		return 7
	default:
		return 8
	}
}

func adminTaskIsActive(status string) bool {
	switch status {
	case "running", "waiting", "paused", "queued":
		return true
	default:
		return false
	}
}

func adminTaskSortTime(item AdminBotTask) time.Time {
	if item.UpdatedAt != nil && !item.UpdatedAt.IsZero() {
		return *item.UpdatedAt
	}
	if item.FinishedAt != nil && !item.FinishedAt.IsZero() {
		return *item.FinishedAt
	}
	if item.StartedAt != nil && !item.StartedAt.IsZero() {
		return *item.StartedAt
	}
	return time.Time{}
}

func timePtrIfSet(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	cp := t.UTC()
	return &cp
}

func timePtrCopy(t *time.Time) *time.Time {
	if t == nil || t.IsZero() {
		return nil
	}
	cp := t.UTC()
	return &cp
}

func (s *Service) srvAllRuns(ctx context.Context, tenantID, userID, instanceID, nodeID string) ([]adminSrvRunRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, nodeID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []adminSrvRunRow `json:"items"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs?limit=" + strconv.Itoa(adminBotTasksFetchLimit)
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (s *Service) srvAllCommitments(ctx context.Context, tenantID, userID, nodeID string) ([]srvCommitmentRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, nodeID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []srvCommitmentRow `json:"items"`
	}
	path := "/api/v1/commitments?limit=" + strconv.Itoa(adminBotTasksFetchLimit)
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func matchesAdminTaskFilter(status, filter string) bool {
	f := strings.ToLower(strings.TrimSpace(filter))
	if f == "" || f == "all" {
		return true
	}
	if f == "active" {
		return adminTaskIsActive(status)
	}
	return status == f
}

// ListBotTasksAdmin returns a paginated list of ongoing and historical tasks
// for a single MBot belonging to the tenant.
func (s *Service) ListBotTasksAdmin(ctx context.Context, tenantID, botID string, page, pageSize int, statusFilter string) (AdminBotTaskList, error) {
	if s == nil {
		return AdminBotTaskList{}, ErrSettingsUnavailable
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return AdminBotTaskList{}, ErrNotFound
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = adminBotTasksDefaultPageSize
	}
	if pageSize > adminBotTasksMaxPageSize {
		pageSize = adminBotTasksMaxPageSize
	}

	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		return AdminBotTaskList{}, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 {
		s.mu.Unlock()
		return AdminBotTaskList{}, ErrNotFound
	}
	bot := rec.Bots[index]
	s.ensureDesktopHydrated(tenantID)
	now := s.now()
	s.dropAbandonedDesktopReserves(tenantID, bot.OwnerUserID, bot.ID, now)

	items := make([]AdminBotTask, 0)
	idxByRun := map[string]int{}
	idxByCommitment := map[string]int{}
	admitCMIDs := map[string]bool{}
	prefix := desktopAdmitKey(tenantID, bot.OwnerUserID, bot.ID, "")

	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		if desktopTaskExpired(state.done, state.delivered, state.finished, now) {
			state.mu.Unlock()
			continue
		}
		row := statusFromState(state)
		started := state.started
		finished := state.finished
		cmid := strings.TrimSpace(state.clientMessageID)
		state.mu.Unlock()

		paused := row.RunID != "" && row.Status == "running" && s.desktopRunPaused(tenantID, bot.OwnerUserID, bot.ID, row.RunID, now)
		st := normalizeAdminTaskStatus(row.Status, "", false, paused)
		if st == "paused" && !paused {
			st = "incomplete"
		}
		summary := firstNonEmptyString(strings.TrimSpace(row.WhereWeAre), strings.TrimSpace(row.Text))
		item := AdminBotTask{
			ID:         firstNonEmptyString(row.RunID, cmid),
			RunID:      row.RunID,
			BotID:      bot.ID,
			Title:      firstNonEmptyString(strings.TrimSpace(row.Task), row.RunID),
			Status:     st,
			Source:     "admit",
			Summary:    clipDesktopRunes(summary, 300),
			Error:      clipDesktopRunes(strings.TrimSpace(row.Error), 300),
			StartedAt:  timePtrIfSet(started),
			FinishedAt: timePtrIfSet(finished),
		}
		if !finished.IsZero() && !started.IsZero() && finished.After(started) {
			item.DurationMs = finished.Sub(started).Milliseconds()
		}
		if item.ID == "" {
			item.ID = bot.ID + "-task"
		}
		idx := len(items)
		items = append(items, item)
		if row.RunID != "" {
			idxByRun[row.RunID] = idx
		}
		if cmid != "" {
			admitCMIDs[cmid] = true
		}
	}

	queueKey := desktopQueueKey(tenantID, bot.OwnerUserID, bot.ID)
	queuedSeen := map[string]bool{}
	queuedCMIDByIdx := map[int]string{}
	for _, qitem := range s.desktopQueues[queueKey] {
		if qitem == nil {
			continue
		}
		st := strings.TrimSpace(qitem.State)
		if st == "" {
			st = "queued"
		}
		if st != "queued" && st != "held" {
			continue
		}
		cmid := strings.TrimSpace(qitem.ClientMessageID)
		if cmid != "" {
			if admitCMIDs[cmid] {
				continue
			}
			queuedSeen[cmid] = true
		}
		qIdx := len(items)
		items = append(items, AdminBotTask{
			ID:        firstNonEmptyString(cmid, "queued-"+qitem.EnqueuedAt.UTC().Format("20060102150405.000")),
			BotID:     bot.ID,
			Title:     firstNonEmptyString(desktopTaskBody(qitem.Content), cmid),
			Status:    "queued",
			Source:    "queue",
			StartedAt: timePtrIfSet(qitem.EnqueuedAt),
		})
		if cmid != "" {
			queuedCMIDByIdx[qIdx] = cmid
		}
	}
	startPrefix := queueKey + "\x01"
	for key, sitem := range s.desktopStarting {
		if sitem == nil || !strings.HasPrefix(key, startPrefix) {
			continue
		}
		cmid := strings.TrimSpace(sitem.ClientMessageID)
		if cmid != "" && (admitCMIDs[cmid] || queuedSeen[cmid]) {
			continue
		}
		if sitem.RunID != "" {
			if _, ok := idxByRun[sitem.RunID]; ok {
				continue
			}
		}
		qIdx := len(items)
		items = append(items, AdminBotTask{
			ID:        firstNonEmptyString(sitem.RunID, cmid, "starting-"+sitem.EnqueuedAt.UTC().Format("20060102150405.000")),
			RunID:     sitem.RunID,
			BotID:     bot.ID,
			Title:     firstNonEmptyString(desktopTaskBody(sitem.Content), sitem.RunID, cmid),
			Status:    "queued",
			Source:    "queue",
			StartedAt: timePtrIfSet(sitem.EnqueuedAt),
		})
		if cmid != "" {
			queuedCMIDByIdx[qIdx] = cmid
		}
	}
	s.mu.Unlock()

	var degraded bool
	var warnings []string
	msgRefByRun := map[string]adminRunMsgRef{}
	instanceID := strings.TrimSpace(bot.InstanceID)
	if instanceID != "" {
		var (
			runs        []adminSrvRunRow
			rerr        error
			commitments []srvCommitmentRow
			cerr        error
			wg          sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			runs, rerr = s.srvAllRuns(ctx, tenantID, bot.OwnerUserID, instanceID, bot.NodeID)
		}()
		go func() {
			defer wg.Done()
			commitments, cerr = s.srvAllCommitments(ctx, tenantID, bot.OwnerUserID, bot.NodeID)
		}()
		wg.Wait()

		liveCMIDs := map[string]bool{}
		if rerr != nil {
			degraded = true
			warnings = append(warnings, rerr.Error())
		} else {
			for _, run := range runs {
				id := strings.TrimSpace(run.ID)
				if id == "" {
					continue
				}
				if owner := strings.TrimSpace(run.Metadata["bot_id"]); owner != "" && owner != bot.ID {
					continue
				}
				if sid, mid := strings.TrimSpace(run.SessionID), strings.TrimSpace(run.UserMessageID); sid != "" && mid != "" && !desktopServerRunControlInput(run.Metadata) {
					cont := strings.ToLower(strings.TrimSpace(run.Metadata["desktop_continuation"]))
					if cont != "1" && cont != "true" && cont != "yes" {
						msgRefByRun[id] = adminRunMsgRef{sessionID: sid, messageID: mid}
					}
				}
				cmid := strings.TrimSpace(run.Metadata["client_message_id"])
				if cmid != "" {
					liveCMIDs[cmid] = true
				}
				title := desktopTaskBody(firstNonEmptyString(
					strings.TrimSpace(run.Metadata["bot_task"]),
					strings.TrimSpace(run.Metadata["task"]),
					strings.TrimSpace(run.Metadata["title"]),
				))
				paused := run.Paused || s.desktopRunPaused(tenantID, bot.OwnerUserID, bot.ID, id, now)
				st := normalizeAdminRunStatus(run, paused)
				outcome := adminRunOutcomeCode(run, st)
				summary := clipDesktopRunes(adminRunOutcomeSummary(run, st), 300)
				if idx, ok := idxByRun[id]; ok {
					existing := &items[idx]
					if existing.Title == "" || existing.Title == id {
						if title != "" {
							existing.Title = title
						}
					}
					if existing.Outcome == "" && outcome != "" {
						existing.Outcome = outcome
					}
					if existing.Summary == "" && summary != "" {
						existing.Summary = summary
					}
					if existing.Error == "" && run.Error != "" {
						existing.Error = clipDesktopRunes(strings.TrimSpace(run.Error), 300)
					}
					if existing.StartedAt == nil && !run.StartedAt.IsZero() {
						existing.StartedAt = timePtrIfSet(run.StartedAt)
					}
					if existing.FinishedAt == nil && run.CompletedAt != nil && !run.CompletedAt.IsZero() {
						existing.FinishedAt = timePtrCopy(run.CompletedAt)
					}
					if existing.DurationMs == 0 && run.DurationMs > 0 {
						existing.DurationMs = run.DurationMs
					} else if existing.DurationMs == 0 && existing.FinishedAt != nil && existing.StartedAt != nil && existing.FinishedAt.After(*existing.StartedAt) {
						existing.DurationMs = existing.FinishedAt.Sub(*existing.StartedAt).Milliseconds()
					}
					if !adminTaskIsActive(st) || (existing.Status == "running" && st != "running") {
						existing.Status = st
					}
					continue
				}
				startedPtr := timePtrIfSet(run.StartedAt)
				finishedPtr := timePtrCopy(run.CompletedAt)
				durMs := run.DurationMs
				if durMs == 0 && finishedPtr != nil && startedPtr != nil && finishedPtr.After(*startedPtr) {
					durMs = finishedPtr.Sub(*startedPtr).Milliseconds()
				}
				idxByRun[id] = len(items)
				items = append(items, AdminBotTask{
					ID:         id,
					RunID:      id,
					BotID:      bot.ID,
					Title:      firstNonEmptyString(title, id),
					Status:     st,
					Outcome:    outcome,
					Source:     "run",
					Summary:    summary,
					Error:      clipDesktopRunes(strings.TrimSpace(run.Error), 300),
					StartedAt:  startedPtr,
					FinishedAt: finishedPtr,
					DurationMs: durMs,
				})
			}
		}

		// Drop queued placeholders whose turn already exists as a run.
		if len(liveCMIDs) > 0 && len(queuedCMIDByIdx) > 0 {
			filtered := make([]AdminBotTask, 0, len(items))
			for idx, item := range items {
				if cmid, isQueued := queuedCMIDByIdx[idx]; isQueued && liveCMIDs[cmid] {
					continue
				}
				filtered = append(filtered, item)
			}
			items = filtered
			// Rebuild run index after filtering.
			idxByRun = map[string]int{}
			for i, item := range items {
				if item.RunID != "" {
					idxByRun[item.RunID] = i
				}
			}
		}

		if cerr != nil {
			degraded = true
			warnings = append(warnings, cerr.Error())
		} else {
			for _, c := range commitments {
				if !commitmentBelongsInTaskList(c, bot.ID, instanceID) {
					continue
				}
				cid := strings.TrimSpace(c.ID)
				runID := strings.TrimSpace(c.ActiveRunID)
				st := normalizeAdminTaskStatus(c.Status, c.WaitReason, false, false)
				summary := firstNonEmptyString(
					strings.TrimSpace(c.OpenQuestion),
					strings.TrimSpace(c.ProgressSummary),
					strings.TrimSpace(c.NextAction),
				)
				if runID != "" {
					if idx, ok := idxByRun[runID]; ok {
						existing := &items[idx]
						existing.CommitmentID = cid
						if strings.TrimSpace(c.Title) != "" && (existing.Title == "" || existing.Title == runID) {
							existing.Title = strings.TrimSpace(c.Title)
						}
						if strings.TrimSpace(c.OpenQuestion) != "" {
							existing.Summary = clipDesktopRunes(strings.TrimSpace(c.OpenQuestion), 300)
						} else if existing.Summary == "" && summary != "" {
							existing.Summary = clipDesktopRunes(summary, 300)
						}
						if existing.Error == "" && strings.TrimSpace(c.Blocker) != "" {
							existing.Error = clipDesktopRunes(strings.TrimSpace(c.Blocker), 300)
						}
						if !c.UpdatedAt.IsZero() {
							existing.UpdatedAt = timePtrIfSet(c.UpdatedAt)
						}
						if st != "running" || (existing.Status != "paused" && existing.Status != "waiting") {
							existing.Status = st
						}
						if cid != "" {
							idxByCommitment[cid] = idx
						}
						continue
					}
				}
				if cid != "" {
					if _, exists := idxByCommitment[cid]; exists {
						continue
					}
					idxByCommitment[cid] = len(items)
				}
				items = append(items, AdminBotTask{
					ID:           firstNonEmptyString(cid, runID),
					RunID:        runID,
					CommitmentID: cid,
					BotID:        bot.ID,
					Title:        firstNonEmptyString(strings.TrimSpace(c.Title), cid, runID),
					Status:       st,
					Source:       "commitment",
					Summary:      clipDesktopRunes(summary, 300),
					Error:        clipDesktopRunes(strings.TrimSpace(c.Blocker), 300),
					StartedAt:    timePtrIfSet(c.CreatedAt),
					UpdatedAt:    timePtrIfSet(c.UpdatedAt),
				})
			}
		}
	}

	filtered := make([]AdminBotTask, 0, len(items))
	for _, item := range items {
		if matchesAdminTaskFilter(item.Status, statusFilter) {
			filtered = append(filtered, item)
		}
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		ri := adminTaskStatusRank(filtered[i].Status)
		rj := adminTaskStatusRank(filtered[j].Status)
		ai := adminTaskIsActive(filtered[i].Status)
		aj := adminTaskIsActive(filtered[j].Status)
		if ai != aj {
			return ai
		}
		if ai && ri != rj {
			return ri < rj
		}
		ti := adminTaskSortTime(filtered[i])
		tj := adminTaskSortTime(filtered[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		if ri != rj {
			return ri < rj
		}
		return filtered[i].ID < filtered[j].ID
	})

	total := len(filtered)
	totalPages := 1
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	paged := make([]AdminBotTask, 0, end-start)
	paged = append(paged, filtered[start:end]...)

	s.backfillAdminTaskTitles(ctx, tenantID, bot, instanceID, paged, msgRefByRun)

	return AdminBotTaskList{
		BotID:       bot.ID,
		BotName:     bot.Name,
		OwnerUserID: bot.OwnerUserID,
		Items:       paged,
		Total:       total,
		Page:        page,
		PageSize:    pageSize,
		TotalPages:  totalPages,
		Degraded:    degraded,
		Warning:     strings.Join(warnings, "; "),
	}, nil
}
