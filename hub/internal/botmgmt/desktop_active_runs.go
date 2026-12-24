package botmgmt

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

// ActiveDesktopRun is one ongoing piece of work for a bot's 任务 tab.
//
// Source "desktop" is a run this Hub admitted and still follows. Source
// "server" is a run MaClawSrv still records as running that this Hub does not
// follow, usually a timer the host started itself. A process restart marks
// leftover running rows interrupted, so a row that is still running is live
// work and is not flagged stale. Status "queued" is an admission still being
// posted: it has no run id yet and is cancelled through the admit-cancel path.
type ActiveDesktopRun struct {
	RunID           string     `json:"run_id"`
	BotID           string     `json:"bot_id"`
	ClientMessageID string     `json:"client_message_id,omitempty"`
	Source          string     `json:"source"`
	Status          string     `json:"status"`
	Task            string     `json:"task,omitempty"`
	Step            string     `json:"step,omitempty"`
	NextStep        string     `json:"next_step,omitempty"`
	Phase           string     `json:"phase,omitempty"`
	WaitingForUser  bool       `json:"waiting_for_user,omitempty"`
	Stale           bool       `json:"stale,omitempty"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	// Paused is set while the run is held at a step boundary by pause.
	Paused         bool       `json:"paused,omitempty"`
	PausedAt       *time.Time `json:"paused_at,omitempty"`
	PauseExpiresAt *time.Time `json:"pause_expires_at,omitempty"`

	// Commitment fields are MaClawSrv's read-only durable-task projection.
	// Hub carries them for display; it does not mutate commitment state.
	CommitmentID              string     `json:"commitment_id,omitempty"`
	CommitmentStatus          string     `json:"commitment_status,omitempty"`
	CommitmentWaitReason      string     `json:"commitment_wait_reason,omitempty"`
	CommitmentExecutionHealth string     `json:"commitment_execution_health,omitempty"`
	CommitmentPriority        int        `json:"commitment_priority,omitempty"`
	CommitmentProgressSummary string     `json:"commitment_progress_summary,omitempty"`
	CommitmentNextAction      string     `json:"commitment_next_action,omitempty"`
	CommitmentOpenQuestion     string     `json:"commitment_open_question,omitempty"`
	CommitmentBlocker          string     `json:"commitment_blocker,omitempty"`
	CommitmentUnverifiedReason string     `json:"commitment_unverified_reason,omitempty"`
	CommitmentNextWakeAt      *time.Time `json:"commitment_next_wake_at,omitempty"`
	CommitmentWakeReason      string     `json:"commitment_wake_reason,omitempty"`
	// CommitmentPendingAsk is the question the duty is parked on, with the
	// choices the bot offered. It is the person's way back into the task:
	// without it a waiting duty only says 「等待回复」 and the answer has to
	// be found in the chat.
	CommitmentPendingAsk *ActiveDesktopPendingAsk `json:"commitment_pending_ask,omitempty"`
}

// ActiveDesktopPendingAsk is one question a duty waits on, with the options
// the bot offered for it.
type ActiveDesktopPendingAsk struct {
	Question       string   `json:"question,omitempty"`
	InputType      string   `json:"input_type,omitempty"`
	Options        []string `json:"options,omitempty"`
	HandoffAnswers bool     `json:"handoff_answers,omitempty"`
	// Requirement / DefaultAnswer / AskedAt / DefaultApplyAt describe how
	// the duty waits: required, or defaultable with a safe option the host
	// applies once DefaultApplyAt passes without a reply.
	Requirement    string     `json:"requirement,omitempty"`
	DefaultAnswer  string     `json:"default_answer,omitempty"`
	AskedAt        *time.Time `json:"asked_at,omitempty"`
	DefaultApplyAt *time.Time `json:"default_apply_at,omitempty"`
}

type srvRunRow struct {
	ID             string            `json:"id"`
	Status         string            `json:"status"`
	WaitingForUser bool              `json:"waiting_for_user"`
	Paused         bool              `json:"paused,omitempty"`
	StartedAt      time.Time         `json:"started_at"`
	Metadata       map[string]string `json:"metadata"`
}

// ActiveDesktopRunsReport wraps ActiveDesktopRuns with partial-degradation
// metadata so clients know when one of the upstream sources (MaClawSrv runs or
// commitments) failed and can preserve prior UI state instead of wiping cards.
type ActiveDesktopRunsReport struct {
	Items         []ActiveDesktopRun `json:"items"`
	Degraded      bool               `json:"degraded,omitempty"`
	PartialErrors []string           `json:"partial_errors,omitempty"`
}

// srvPendingAsk is the question a duty is parked on, as MaClawSrv
// projects it. The choices travel with it: the task list shows the same
// buttons the chat offered.
type srvPendingAsk struct {
	Question       string     `json:"question,omitempty"`
	InputType      string     `json:"input_type,omitempty"`
	Options        []string   `json:"options,omitempty"`
	HandoffAnswers bool       `json:"handoff_answers,omitempty"`
	Requirement    string     `json:"requirement,omitempty"`
	DefaultAnswer  string     `json:"default_answer,omitempty"`
	AskedAt        *time.Time `json:"asked_at,omitempty"`
	DefaultApplyAt *time.Time `json:"default_apply_at,omitempty"`
}

// srvCommitmentRow is the subset of MaClawSrv's commitment projection the
// task list needs. It stays a projection: Hub may display it, but commitment
// commands and state transitions remain MaClawSrv's control-plane authority.
type srvCommitmentRow struct {
	ID                string         `json:"id"`
	BotID             string         `json:"bot_id"`
	Title             string         `json:"title"`
	Status            string         `json:"status"`
	WaitReason        string         `json:"wait_reason"`
	ExecutionHealth   string         `json:"execution_health"`
	Priority          int            `json:"priority"`
	ProgressSummary   string         `json:"progress_summary"`
	NextAction        string         `json:"next_action"`
	OpenQuestion      string         `json:"open_question"`
	PendingAsk        *srvPendingAsk `json:"pending_ask,omitempty"`
	Blocker           string         `json:"blocker"`
	UnverifiedReason  string         `json:"unverified_reason"`
	ActiveRunID       string         `json:"active_run_id"`
	ExecutionEpoch    int            `json:"execution_epoch"`
	CheckpointVersion int            `json:"checkpoint_version"`
	NextWakeAt        time.Time      `json:"next_wake_at"`
	WakeReason        string         `json:"wake_reason"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

// ActiveDesktopRuns lists the bot's ongoing runs: Hub-followed desktop runs,
// pending admissions, and MaClawSrv runs still marked running. A MaClawSrv
// read failure leaves the Hub rows in place.
func (s *Service) ActiveDesktopRuns(ctx context.Context, tenantID, userID, botID string) ([]ActiveDesktopRun, error) {
	report, err := s.ActiveDesktopRunsWithMeta(ctx, tenantID, userID, botID)
	if err != nil {
		return nil, err
	}
	return report.Items, nil
}

// ActiveDesktopRunsWithMeta returns the merged active runs along with explicit
// degradation flags if any remote MaClawSrv read failed.
func (s *Service) ActiveDesktopRunsWithMeta(ctx context.Context, tenantID, userID, botID string) (ActiveDesktopRunsReport, error) {
	var report ActiveDesktopRunsReport
	if s == nil {
		return report, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return report, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return report, ErrNotFound
	}
	botID = rec.Bots[index].ID
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)

	items := make([]ActiveDesktopRun, 0)
	seen := map[string]bool{}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	prefix := desktopAdmitKey(tenantID, userID, botID, "")
	admitMessageIDs := map[string]bool{}
	now := s.now()
	s.dropAbandonedDesktopReserves(tenantID, userID, botID, now)
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		if state.done {
			state.mu.Unlock()
			continue
		}
		row := ActiveDesktopRun{
			RunID:           strings.TrimSpace(state.runID),
			BotID:           state.botID,
			ClientMessageID: strings.TrimSpace(state.clientMessageID),
			Source:          "desktop",
			Status:          "running",
			Task:            desktopTaskBody(state.task),
			Step:            strings.TrimSpace(state.activity),
			NextStep:        strings.TrimSpace(state.progressNext),
			Phase:           strings.TrimSpace(state.phase),
		}
		if row.Step == "" {
			row.Step = strings.TrimSpace(state.progressWhere)
		}
		if row.RunID == "" {
			row.Status = "queued"
		}
		if !state.started.IsZero() {
			t := state.started
			row.StartedAt = &t
		}
		state.mu.Unlock()
		if row.RunID != "" {
			seen[row.RunID] = true
		}
		if row.ClientMessageID != "" {
			admitMessageIDs[row.ClientMessageID] = true
		}
		items = append(items, row)
	}

	// Messages parked because the bot is at its parallel-run cap (or the
	// person still has the keyboard) are already accepted work. The task list
	// must show them as queued; otherwise the chat knows about five orders
	// while the task tab can only name the three that already have run ids.
	queueKey := desktopQueueKey(tenantID, userID, botID)
	queuedSeen := map[string]bool{}
	for _, item := range s.desktopQueues[queueKey] {
		if item == nil {
			continue
		}
		state := strings.TrimSpace(item.State)
		if state == "" {
			state = "queued"
		}
		if state != "queued" && state != "held" {
			continue
		}
		cmid := strings.TrimSpace(item.ClientMessageID)
		if cmid != "" {
			if admitMessageIDs[cmid] {
				continue
			}
			queuedSeen[cmid] = true
		}
		row := ActiveDesktopRun{
			BotID:           botID,
			ClientMessageID: cmid,
			Source:          "queue",
			Status:          "queued",
			Task:            desktopTaskBody(item.Content),
			Phase:           strings.TrimSpace(item.Phase),
			CommitmentID:    strings.TrimSpace(item.CommitmentID),
		}
		if !item.EnqueuedAt.IsZero() {
			t := item.EnqueuedAt
			row.StartedAt = &t
		}
		items = append(items, row)
	}
	// A popped item is absent from the queue while its admission is being
	// posted. Keep it visible in the same queued state until the admit row or
	// its run id takes over.
	startPrefix := queueKey + "\x01"
	for key, item := range s.desktopStarting {
		if item == nil || !strings.HasPrefix(key, startPrefix) {
			continue
		}
		cmid := strings.TrimSpace(item.ClientMessageID)
		if (cmid != "" && queuedSeen[cmid]) || (cmid != "" && admitMessageIDs[cmid]) || (item.RunID != "" && seen[item.RunID]) {
			continue
		}
		row := ActiveDesktopRun{
			BotID:           botID,
			ClientMessageID: cmid,
			Source:          "queue",
			Status:          "queued",
			Task:            desktopTaskBody(item.Content),
			Phase:           strings.TrimSpace(item.Phase),
			CommitmentID:    strings.TrimSpace(item.CommitmentID),
		}
		if !item.EnqueuedAt.IsZero() {
			t := item.EnqueuedAt
			row.StartedAt = &t
		}
		items = append(items, row)
	}
	s.mu.Unlock()

	if instanceID != "" {
		rows, err := s.srvRunningRuns(ctx, tenantID, userID, instanceID, rec.Bots[index].NodeID)
		if err != nil {
			report.Degraded = true
			report.PartialErrors = append(report.PartialErrors, "srv_runs")
		} else {
			for _, run := range rows {
				id := strings.TrimSpace(run.ID)
				if id == "" {
					continue
				}
				if owner := strings.TrimSpace(run.Metadata["bot_id"]); owner != "" && owner != botID {
					continue
				}
				cmid := strings.TrimSpace(run.Metadata["client_message_id"])
				srvTask := desktopTaskBody(strings.TrimSpace(run.Metadata["bot_task"]))
				if seen[id] {
					for i := range items {
						if items[i].RunID == id {
							items[i].WaitingForUser = run.WaitingForUser
							if run.Paused {
								items[i].Paused = true
							}
							if items[i].ClientMessageID == "" && cmid != "" {
								items[i].ClientMessageID = cmid
							}
							if items[i].Task == "" {
								items[i].Task = srvTask
							}
							if items[i].Phase == "" {
								items[i].Phase = strings.TrimSpace(run.Metadata["bot_phase"])
							}
							if items[i].StartedAt == nil && !run.StartedAt.IsZero() {
								t := run.StartedAt
								items[i].StartedAt = &t
							}
						}
					}
					items = dropDuplicateQueueRows(items, cmid)
					continue
				}
				// Absorb an empty-runID reserve (sync POST or slow async admit)
				// that represents this same live run so the task tab never
				// renders a duplicate 「排队中」 row beside the live 「进行中」 row.
				if absorbDesktopReserve(items, id, cmid, srvTask, run) {
					seen[id] = true
					if cmid != "" {
						admitMessageIDs[cmid] = true
					}
					items = dropDuplicateQueueRows(items, cmid)
					continue
				}
				items = dropDuplicateQueueRows(items, cmid)
				row := ActiveDesktopRun{
					RunID:           id,
					BotID:           botID,
					ClientMessageID: cmid,
					Source:          "server",
					Status:          "running",
					Task:            srvTask,
					Phase:           strings.TrimSpace(run.Metadata["bot_phase"]),
					WaitingForUser:  run.WaitingForUser,
					Paused:          run.Paused,
				}
				if !run.StartedAt.IsZero() {
					t := run.StartedAt
					row.StartedAt = &t
				}
				seen[id] = true
				items = append(items, row)
			}
		}
	}
	if instanceID != "" {
		commitments, err := s.srvOpenCommitments(ctx, tenantID, userID, rec.Bots[index].NodeID)
		if err != nil {
			report.Degraded = true
			report.PartialErrors = append(report.PartialErrors, "srv_commitments")
		} else {
			items = mergeCommitmentProjections(items, commitments, botID, instanceID)
		}
	}
	s.markPausedRuns(tenantID, userID, botID, items)
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := activeDesktopRunSortRank(items[i]), activeDesktopRunSortRank(items[j])
		if ri != rj {
			return ri < rj
		}
		if items[i].CommitmentPriority != items[j].CommitmentPriority {
			return items[i].CommitmentPriority > items[j].CommitmentPriority
		}
		var a, b time.Time
		if items[i].StartedAt != nil {
			a = *items[i].StartedAt
		}
		if items[j].StartedAt != nil {
			b = *items[j].StartedAt
		}
		return a.After(b)
	})
	report.Items = items
	return report, nil
}

// activeDesktopRunSortRank puts tasks waiting on the person's reply at the top,
// followed by actively running work, then queued/background/paused waits.
func activeDesktopRunSortRank(row ActiveDesktopRun) int {
	if activeDesktopRunNeedsUser(row) {
		return 0
	}
	if activeDesktopRunOngoing(row.Status) {
		return 1
	}
	return 2
}

func activeDesktopRunNeedsUser(row ActiveDesktopRun) bool {
	if commitmentProjectionTerminal(row.CommitmentStatus) || commitmentProjectionTerminal(row.Status) {
		return false
	}
	if row.WaitingForUser {
		return true
	}
	switch strings.TrimSpace(row.CommitmentWaitReason) {
	case "user_input", "manual_review":
		return true
	default:
		return false
	}
}

func activeDesktopRunOngoing(status string) bool {
	switch strings.TrimSpace(status) {
	case "running", "in_progress", "verifying":
		return true
	default:
		return false
	}
}

// absorbDesktopReserve upgrades an in-flight empty-runID reserve in items when
// MaClawSrv already reports the live run for that same turn. Matching first by
// client_message_id (exact) and second by identical task text (fallback for
// runs whose metadata lacks client_message_id) prevents a synchronous POST or
// slow async admit from appearing twice: once as 「排队中」 and once as 「进行中」.
func absorbDesktopReserve(items []ActiveDesktopRun, runID, cmid, srvTask string, run srvRunRow) bool {
	upgrade := func(i int) bool {
		items[i].RunID = runID
		items[i].Status = "running"
		items[i].WaitingForUser = run.WaitingForUser
		if run.Paused {
			items[i].Paused = true
		}
		if items[i].ClientMessageID == "" && cmid != "" {
			items[i].ClientMessageID = cmid
		}
		if items[i].Task == "" {
			items[i].Task = srvTask
		}
		if items[i].Phase == "" {
			items[i].Phase = strings.TrimSpace(run.Metadata["bot_phase"])
		}
		if items[i].StartedAt == nil && !run.StartedAt.IsZero() {
			t := run.StartedAt
			items[i].StartedAt = &t
		}
		return true
	}
	if cmid != "" {
		for i := range items {
			if items[i].Source == "desktop" && items[i].RunID == "" && items[i].ClientMessageID == cmid {
				return upgrade(i)
			}
		}
	}
	if srvTask != "" {
		for i := range items {
			if items[i].Source == "desktop" && items[i].RunID == "" && items[i].Task != "" && items[i].Task == srvTask {
				return upgrade(i)
			}
		}
	}
	return false
}

// dropDuplicateQueueRows removes queued/starting placeholders for a turn that
// already has a live running row from MaClawSrv.
func dropDuplicateQueueRows(items []ActiveDesktopRun, cmid string) []ActiveDesktopRun {
	if cmid == "" {
		return items
	}
	out := items[:0]
	for _, item := range items {
		if item.Source == "queue" && item.ClientMessageID == cmid {
			continue
		}
		out = append(out, item)
	}
	return out
}

func commitmentOwnedByBot(c srvCommitmentRow, botID, instanceID string) bool {
	owner := strings.TrimSpace(c.BotID)
	return owner != "" && (owner == strings.TrimSpace(botID) || owner == strings.TrimSpace(instanceID))
}

func commitmentProjectionTerminal(status string) bool {
	switch strings.TrimSpace(status) {
	case "completed", "closed":
		return true
	default:
		return false
	}
}

// commitmentWaitsOnTimer reports a commitment that is only waiting for its
// next timer tick. Such a duty is a scheduled future: nothing is running,
// nobody is being asked, and the schedule's own edge will wake it on time. It
// is not a task, so it does not belong in the task list — the 定时任务 tab
// lists the schedule itself. The commitment stays open in MaClawSrv and keeps
// firing; hiding the row changes what the person sees, not what runs.
func commitmentWaitsOnTimer(c srvCommitmentRow) bool {
	if strings.TrimSpace(c.WaitReason) != "timer" {
		return false
	}
	// A duty that is actually being executed is not a scheduled future, even
	// if a projection left a timer wait reason on it. Hiding a running duty
	// would hide live work, so only the idle wait is hidden.
	switch strings.TrimSpace(c.Status) {
	case "in_progress", "verifying":
		return false
	}
	return true
}

// commitmentBelongsInTaskList reports whether a commitment may take part in
// the task list: it must be this bot's duty, must not be terminal, and must
// not be a duty that is only waiting for its next timer tick.
func commitmentBelongsInTaskList(c srvCommitmentRow, botID, instanceID string) bool {
	if !commitmentOwnedByBot(c, botID, instanceID) || commitmentProjectionTerminal(c.Status) {
		return false
	}
	return !commitmentWaitsOnTimer(c)
}

func applyCommitmentProjection(row *ActiveDesktopRun, c srvCommitmentRow) {
	if row == nil {
		return
	}
	row.CommitmentID = strings.TrimSpace(c.ID)
	row.CommitmentStatus = strings.TrimSpace(c.Status)
	row.CommitmentWaitReason = strings.TrimSpace(c.WaitReason)
	row.CommitmentExecutionHealth = strings.TrimSpace(c.ExecutionHealth)
	row.CommitmentPriority = c.Priority
	row.CommitmentProgressSummary = strings.TrimSpace(c.ProgressSummary)
	row.CommitmentNextAction = strings.TrimSpace(c.NextAction)
	row.CommitmentOpenQuestion = strings.TrimSpace(c.OpenQuestion)
	row.CommitmentBlocker = strings.TrimSpace(c.Blocker)
	row.CommitmentUnverifiedReason = strings.TrimSpace(c.UnverifiedReason)
	row.CommitmentWakeReason = strings.TrimSpace(c.WakeReason)
	if !c.NextWakeAt.IsZero() {
		t := c.NextWakeAt
		row.CommitmentNextWakeAt = &t
	}
	if row.Task == "" {
		row.Task = strings.TrimSpace(c.Title)
	}
	if row.Step == "" {
		switch {
		case row.CommitmentOpenQuestion != "":
			row.Step = row.CommitmentOpenQuestion
		case row.CommitmentBlocker != "":
			row.Step = row.CommitmentBlocker
		default:
			row.Step = row.CommitmentProgressSummary
		}
	}
	if row.NextStep == "" {
		row.NextStep = row.CommitmentNextAction
	}
	switch row.CommitmentWaitReason {
	case "user_input", "manual_review":
		row.WaitingForUser = true
	case "user_pause":
		row.Paused = true
	}
	// The question the duty is parked on travels with it, so the task list can
	// offer the answer next to the task instead of only naming the wait. A duty
	// that waits on something else (a timer, an external job) never gets one.
	if row.WaitingForUser && c.PendingAsk != nil {
		ask := &ActiveDesktopPendingAsk{
			Question:       strings.TrimSpace(c.PendingAsk.Question),
			InputType:      strings.TrimSpace(c.PendingAsk.InputType),
			HandoffAnswers: c.PendingAsk.HandoffAnswers,
			Requirement:    strings.TrimSpace(c.PendingAsk.Requirement),
			DefaultAnswer:  strings.TrimSpace(c.PendingAsk.DefaultAnswer),
		}
		if c.PendingAsk.AskedAt != nil && !c.PendingAsk.AskedAt.IsZero() {
			t := *c.PendingAsk.AskedAt
			ask.AskedAt = &t
		}
		if c.PendingAsk.DefaultApplyAt != nil && !c.PendingAsk.DefaultApplyAt.IsZero() {
			t := *c.PendingAsk.DefaultApplyAt
			ask.DefaultApplyAt = &t
		}
		for _, option := range c.PendingAsk.Options {
			if trimmed := strings.TrimSpace(option); trimmed != "" {
				ask.Options = append(ask.Options, trimmed)
			}
		}
		if ask.Question != "" || len(ask.Options) > 0 {
			row.CommitmentPendingAsk = ask
		}
	}
	if row.StartedAt == nil && !c.CreatedAt.IsZero() {
		t := c.CreatedAt
		row.StartedAt = &t
	}
}

// mergeCommitmentProjections overlays MaClawSrv's durable commitments onto
// the run-shaped rows the GUI already understands. Rows without a live run
// still appear while their commitment is waiting, because the task tab is a
// responsibility list rather than a process list.
//
// A commitment that is only waiting for its next timer tick is the one
// exception: it is a scheduled future, not a responsibility the person is
// being asked about, so it never becomes a row and never paints one.
func mergeCommitmentProjections(items []ActiveDesktopRun, commitments []srvCommitmentRow, botID, instanceID string) []ActiveDesktopRun {
	if len(commitments) == 0 {
		return items
	}
	byRun := make(map[string]srvCommitmentRow, len(commitments))
	byID := make(map[string]srvCommitmentRow, len(commitments))
	for _, c := range commitments {
		if !commitmentBelongsInTaskList(c, botID, instanceID) {
			continue
		}
		byID[strings.TrimSpace(c.ID)] = c
		if runID := strings.TrimSpace(c.ActiveRunID); runID != "" {
			byRun[runID] = c
		}
	}
	applied := map[string]bool{}
	appliedCommitments := map[string]bool{}
	for i := range items {
		if commitmentID := strings.TrimSpace(items[i].CommitmentID); commitmentID != "" {
			if c, ok := byID[commitmentID]; ok {
				applyCommitmentProjection(&items[i], c)
				appliedCommitments[commitmentID] = true
				if runID := strings.TrimSpace(items[i].RunID); runID != "" {
					applied[runID] = true
				}
				continue
			}
		}
		c, ok := byRun[strings.TrimSpace(items[i].RunID)]
		if !ok {
			continue
		}
		applyCommitmentProjection(&items[i], c)
		applied[strings.TrimSpace(items[i].RunID)] = true
		appliedCommitments[strings.TrimSpace(c.ID)] = true
	}
	for _, c := range commitments {
		if !commitmentBelongsInTaskList(c, botID, instanceID) || appliedCommitments[strings.TrimSpace(c.ID)] {
			continue
		}
		runID := strings.TrimSpace(c.ActiveRunID)
		if runID != "" && applied[runID] {
			continue
		}
		row := ActiveDesktopRun{
			RunID:    runID,
			BotID:    botID,
			Source:   "commitment",
			Status:   strings.TrimSpace(c.Status),
			Task:     strings.TrimSpace(c.Title),
			NextStep: strings.TrimSpace(c.NextAction),
		}
		applyCommitmentProjection(&row, c)
		items = append(items, row)
	}
	return items
}

func (s *Service) srvRunningRuns(ctx context.Context, tenantID, userID, instanceID, nodeID string) ([]srvRunRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, nodeID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []srvRunRow `json:"items"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID) + "/runs?status=running&limit=50"
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	kept := out.Items[:0]
	for _, run := range out.Items {
		if strings.TrimSpace(run.Status) == "running" {
			kept = append(kept, run)
		}
	}
	return kept, nil
}

func (s *Service) srvOpenCommitments(ctx context.Context, tenantID, userID, nodeID string) ([]srvCommitmentRow, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, nodeID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []srvCommitmentRow `json:"items"`
	}
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, "/api/v1/commitments?open=1&limit=200", nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// loadDesktopCommitmentForCommand validates that a projection belongs to the
// bot in the user-facing route and returns the authenticated owner token for
// the follow-up command. Hub never writes commitment state itself.
func (s *Service) loadDesktopCommitmentForCommand(ctx context.Context, tenantID, userID, botID, commitmentID string) (srvCommitmentRow, record, string, error) {
	var zero srvCommitmentRow
	if s == nil {
		return zero, record{}, "", ErrSettingsUnavailable
	}
	commitmentID = strings.TrimSpace(commitmentID)
	if commitmentID == "" {
		return zero, record{}, "", ErrNotFound
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return zero, record{}, "", err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return zero, record{}, "", ErrNotFound
	}
	botID = rec.Bots[index].ID
	if strings.TrimSpace(rec.Bots[index].InstanceID) == "" {
		return zero, record{}, "", ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	fresh, token, err := s.ownerTokenOn(ctx, tenantID, userID, rec.Bots[index].NodeID)
	if err != nil {
		return zero, record{}, "", err
	}
	path := "/api/v1/commitments/" + url.PathEscape(commitmentID)
	var projection srvCommitmentRow
	if err := s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodGet, path, nil, &projection); err != nil {
		return zero, record{}, "", err
	}
	if !commitmentOwnedByBot(projection, botID, strings.TrimSpace(rec.Bots[index].InstanceID)) {
		return zero, record{}, "", ErrNotFound
	}
	return projection, fresh, token, nil
}

// desktopCommitmentProjection is Hub's validated read-only view of one
// commitment, used to distinguish a user-input wait from a timer/external wait.
func (s *Service) desktopCommitmentProjection(ctx context.Context, tenantID, userID, botID, commitmentID string) (srvCommitmentRow, error) {
	projection, _, _, err := s.loadDesktopCommitmentForCommand(ctx, tenantID, userID, botID, commitmentID)
	return projection, err
}

func classifyCommitmentError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrSrvNotFound) {
		return ErrNotFound
	}
	var se *upstream.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusConflict:
			return ErrCommitmentClosed
		case http.StatusNotFound:
			return ErrNotFound
		}
	}
	return err
}

// commandDesktopCommitment forwards one command to MaClawSrv's commitment
// authority after validating the projection belongs to the bot.
func (s *Service) commandDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID, action string, body any) (srvCommitmentRow, error) {
	var zero srvCommitmentRow
	if s == nil {
		return zero, ErrSettingsUnavailable
	}
	action = strings.Trim(strings.TrimSpace(action), "/")
	if action == "" {
		return zero, ErrNotFound
	}
	projection, fresh, token, err := s.loadDesktopCommitmentForCommand(ctx, tenantID, userID, botID, commitmentID)
	if err != nil {
		return zero, classifyCommitmentError(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out map[string]any
	path := "/api/v1/commitments/" + url.PathEscape(strings.TrimSpace(commitmentID)) + "/" + action
	if err := classifyCommitmentError(s.authAsOwner(ctx, tenantID, userID, &fresh, &token, http.MethodPost, path, body, &out)); err != nil {
		return zero, err
	}
	return projection, nil
}

// CancelDesktopCommitment forwards one user's cancel command to MaClawSrv's
// commitment authority and clears any local pause marker, takeover/keyboard
// hold, and attention banner owned by that task so cancelling a handoff task
// from the task list never leaves the desktop pinned.
func (s *Service) CancelDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	projection, fresh, token, err := s.loadDesktopCommitmentForCommand(ctx, tenantID, userID, botID, commitmentID)
	if err != nil {
		return classifyCommitmentError(err)
	}
	postCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out map[string]any
	path := "/api/v1/commitments/" + url.PathEscape(strings.TrimSpace(commitmentID)) + "/cancel"
	if err := s.authAsOwner(postCtx, tenantID, userID, &fresh, &token, http.MethodPost, path, map[string]string{"reason": "user_cancelled"}, &out); err != nil {
		return classifyCommitmentError(err)
	}
	activeRunID := strings.TrimSpace(projection.ActiveRunID)
	s.clearStoppedDesktopRun(tenantID, userID, botID, activeRunID)
	handoffAsk := projection.PendingAsk != nil && projection.PendingAsk.HandoffAnswers
	if activeRunID != "" || handoffAsk || s.personHasBotKeyboard(tenantID, userID, botID) {
		s.releaseStoppedDesktop(ctx, desktopSteerRequest{TenantID: tenantID, UserID: userID, BotID: botID})
		s.forgetDesktopAttention(tenantID, userID, botID)
	}
	return nil
}

// CompleteDesktopCommitment forwards a person's confirmation that a waiting or
// unverified commitment is already done to MaClawSrv's commitment authority
// and releases any local pause/handoff state owned by that task.
func (s *Service) CompleteDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	projection, fresh, token, err := s.loadDesktopCommitmentForCommand(ctx, tenantID, userID, botID, commitmentID)
	if err != nil {
		return classifyCommitmentError(err)
	}
	postCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out map[string]any
	path := "/api/v1/commitments/" + url.PathEscape(strings.TrimSpace(commitmentID)) + "/complete"
	if err := s.authAsOwner(postCtx, tenantID, userID, &fresh, &token, http.MethodPost, path, map[string]string{"reason": "confirmed_completed_by_user"}, &out); err != nil {
		return classifyCommitmentError(err)
	}
	activeRunID := strings.TrimSpace(projection.ActiveRunID)
	s.clearStoppedDesktopRun(tenantID, userID, botID, activeRunID)
	handoffAsk := projection.PendingAsk != nil && projection.PendingAsk.HandoffAnswers
	if activeRunID != "" || handoffAsk || s.personHasBotKeyboard(tenantID, userID, botID) {
		s.releaseStoppedDesktop(ctx, desktopSteerRequest{TenantID: tenantID, UserID: userID, BotID: botID})
		s.forgetDesktopAttention(tenantID, userID, botID)
	}
	return nil
}

func (s *Service) PauseDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID string) error {
	_, err := s.commandDesktopCommitment(ctx, tenantID, userID, botID, commitmentID, "pause", map[string]any{"reason": "user_pause", "timeout_sec": 0})
	return err
}

func (s *Service) ResumeDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID string) error {
	projection, err := s.commandDesktopCommitment(ctx, tenantID, userID, botID, commitmentID, "resume", map[string]string{})
	if err != nil {
		return err
	}
	// Drop only this commitment's cached pause entry so sibling paused tasks on
	// the same bot remain intact while ActiveDesktopRuns immediately reflects
	// the resumed task.
	if activeRunID := strings.TrimSpace(projection.ActiveRunID); activeRunID != "" {
		s.runPauses.Delete(runPauseKey(tenantID, userID, botID, activeRunID))
		if canonBot := strings.TrimSpace(projection.BotID); canonBot != "" && canonBot != strings.TrimSpace(botID) {
			s.runPauses.Delete(runPauseKey(tenantID, userID, canonBot, activeRunID))
		}
	}
	return nil
}

func (s *Service) ReprioritizeDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID string, priority int) error {
	if priority < -100 || priority > 100 {
		return ErrInvalidInput
	}
	_, err := s.commandDesktopCommitment(ctx, tenantID, userID, botID, commitmentID, "reprioritize", map[string]any{"priority": priority})
	return err
}

// AnswerDesktopCommitment records the person's answer. messageID is the
// client id of the message that carries it: MaClawSrv keys the recovery
// wakeup on it, so two identical sentences still start two turns while a
// retried post stays deduplicated.
//
// When the answered question belongs to a desktop handoff (or while the
// person still holds this bot's keyboard), Hub also ends the takeover and
// releases the keyboard pin + attention reason BEFORE posting the answer so
// MaClawSrv's immediate question_answered wakeup never races a stale hold.
func (s *Service) AnswerDesktopCommitment(ctx context.Context, tenantID, userID, botID, commitmentID, answer, messageID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return ErrInvalidInput
	}
	projection, fresh, token, err := s.loadDesktopCommitmentForCommand(ctx, tenantID, userID, botID, commitmentID)
	if err != nil {
		return classifyCommitmentError(err)
	}
	if commitmentProjectionTerminal(projection.Status) {
		return ErrCommitmentClosed
	}
	waitsOnPerson := strings.TrimSpace(projection.Status) == "waiting" &&
		(strings.TrimSpace(projection.WaitReason) == "user_input" || strings.TrimSpace(projection.WaitReason) == "manual_review")
	handoffAsk := projection.PendingAsk != nil && projection.PendingAsk.HandoffAnswers
	releaseDesktop := handoffAsk || desktop.IsReturnControlMessage(answer) || s.personHasBotKeyboard(tenantID, userID, botID)
	// Release keyboard takeover before posting when waiting on the person so
	// MaClawSrv's immediate question_answered wakeup never races a stale hold,
	// but keep desktop attention until the POST succeeds so a delivery error
	// never leaves the user with a cleared banner and an undelivered answer.
	if waitsOnPerson && releaseDesktop {
		s.releaseStoppedDesktop(ctx, desktopSteerRequest{TenantID: tenantID, UserID: userID, BotID: botID})
	}
	postCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var out map[string]any
	path := "/api/v1/commitments/" + url.PathEscape(strings.TrimSpace(commitmentID)) + "/answers"
	body := map[string]string{"answer": answer, "message_id": strings.TrimSpace(messageID)}
	if err := s.authAsOwner(postCtx, tenantID, userID, &fresh, &token, http.MethodPost, path, body, &out); err != nil {
		classified := classifyCommitmentError(err)
		if errors.Is(classified, ErrCommitmentClosed) && releaseDesktop {
			s.forgetDesktopAttention(tenantID, userID, botID)
		}
		return classified
	}
	if releaseDesktop {
		if !waitsOnPerson {
			s.releaseStoppedDesktop(ctx, desktopSteerRequest{TenantID: tenantID, UserID: userID, BotID: botID})
		}
		s.forgetDesktopAttention(tenantID, userID, botID)
	}
	return nil
}
