package botmgmt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A finished desktop run stays available until the GUI has shown it. Six hours
// is enough for a result the person already received. A result nobody has
// seen yet waits out a weekend offline.
const (
	desktopTaskDeliveredKeep   = 6 * time.Hour
	desktopTaskUndeliveredKeep = 7 * 24 * time.Hour
	desktopTaskMediaRetry      = 2 * time.Minute
	desktopTaskTextKeep        = 4000
	desktopTaskLabelKeep       = 80
	desktopTaskStatusKeep      = 800
	desktopTaskListCap         = 8
)

// desktopTaskPin is the durable slice of one admitted run. The screenshot
// bytes stay in memory with the live reply; this record is the text, the
// status, and whether the GUI has already been given that result.
type desktopTaskPin struct {
	UserID             string `json:"user_id"`
	BotID              string `json:"bot_id"`
	RunID              string `json:"run_id"`
	InstanceID         string `json:"instance_id,omitempty"`
	Task               string `json:"task"`
	Phase              string `json:"phase,omitempty"`
	Status             string `json:"status"`
	Text               string `json:"text,omitempty"`
	SendToUser         string `json:"send_to_user,omitempty"`
	AskUserInputType   string `json:"ask_user_input_type,omitempty"`
	AskUserSecretName  string `json:"ask_user_secret_name,omitempty"`
	AskUserQuestion    string `json:"ask_user_question,omitempty"`
	AskUserOptionsJSON string `json:"ask_user_options_json,omitempty"`
	Error              string `json:"error,omitempty"`
	Handoff            bool   `json:"handoff,omitempty"`
	Attention          string `json:"attention,omitempty"`
	Delivered          bool   `json:"delivered,omitempty"`
	Started            string `json:"started,omitempty"`
	Finished           string `json:"finished,omitempty"`
	ClientMessageID    string `json:"client_message_id,omitempty"`
	Session            string `json:"session,omitempty"`
	DesktopUser        string `json:"desktop_user,omitempty"`
	TaskOutcome        string `json:"task_outcome,omitempty"`
	Continuation       bool   `json:"continuation,omitempty"`
}

// DesktopTaskStatus is one run as a status question would see it.
type DesktopTaskStatus struct {
	RunID  string `json:"run_id"`
	BotID  string `json:"bot_id"`
	Task   string `json:"task"`
	Status string `json:"status"`
	// Continuation marks a hand-back or resume turn: Task holds the control
	// instruction, so a status answer names the continuation, not that text.
	Continuation bool `json:"continuation,omitempty"`
	// ControlInput marks a machine-written round: Task holds engine text
	// (a timer's action, with its command in it), so a status answer names
	// the work, not that text.
	ControlInput bool      `json:"control_input,omitempty"`
	Text         string    `json:"text,omitempty"`
	Error        string    `json:"error,omitempty"`
	WhereWeAre   string    `json:"where_we_are,omitempty"`
	NextStep     string    `json:"next_step,omitempty"`
	OpenProblems string    `json:"open_problems,omitempty"`
	TaskOutcome  string    `json:"task_outcome,omitempty"`
	Started      time.Time `json:"-"`
}

// DesktopTaskDelivery is one finished run the GUI has not shown yet.
type DesktopTaskDelivery struct {
	BotID  string `json:"bot_id"`
	RunID  string `json:"run_id"`
	Task   string `json:"task"`
	Status string `json:"status"`
	Phase  string `json:"phase,omitempty"`
	Reply  Reply  `json:"reply"`
	Error  string `json:"error,omitempty"`
	// ClientMessageID is the original turn key the caller chose before the
	// admission began. Delivery has to carry it separately from RunID: the GUI
	// may have restarted before it ever learned that run id, but its pending
	// transcript is keyed by this client id.
	ClientMessageID string `json:"client_message_id,omitempty"`
	// Session is the srv conversation this turn was routed into. It lets the
	// receiving client attach the result to the same thread rather than only
	// to the bot's flat transcript.
	Session string `json:"session,omitempty"`
	// Continuation marks a hand-back or resume turn: Task holds the control
	// instruction, not the person's request, so it is not worth quoting.
	Continuation bool `json:"continuation,omitempty"`
	// ControlInput marks a machine-injected instruction turn (the long-job
	// outcome brief and its siblings): the input is engine text, so the
	// client must not quote it as the person's request either.
	ControlInput bool `json:"control_input,omitempty"`
}

func newRunningDesktopTask(job admittedDesktopFollow) *desktopAdmitState {
	started := job.Started
	if started.IsZero() {
		started = time.Now()
	}
	return &desktopAdmitState{
		task:            clipDesktopRunes(job.Task, 500),
		status:          "running",
		userID:          strings.TrimSpace(job.UserID),
		botID:           strings.TrimSpace(job.BotID),
		runID:           strings.TrimSpace(job.RunID),
		instanceID:      strings.TrimSpace(job.InstanceID),
		phase:           strings.TrimSpace(job.Phase),
		started:         started,
		clientMessageID: strings.TrimSpace(job.ClientMessageID),
		session:         strings.TrimSpace(job.Session),
		desktopUser:     strings.TrimSpace(job.DesktopUser),
		continuation:    job.Continuation,
	}
}

func desktopTaskExpired(done, delivered bool, finished, now time.Time) bool {
	if !done || finished.IsZero() {
		return false
	}
	age := now.Sub(finished)
	if delivered {
		return age > desktopTaskDeliveredKeep
	}
	return age > desktopTaskUndeliveredKeep
}

func clipDesktopRunes(text string, max int) string {
	text = strings.TrimSpace(text)
	if max <= 0 || utf8.RuneCountInString(text) <= max {
		return text
	}
	runes := []rune(text)
	return string(runes[:max])
}

func (st *desktopAdmitState) pinLocked() *desktopTaskPin {
	if st == nil {
		return nil
	}
	status := strings.TrimSpace(st.status)
	if status == "" {
		if st.done {
			status = "succeeded"
		} else {
			status = "running"
		}
	}
	errText := ""
	if st.err != nil {
		errText = clipDesktopRunes(st.err.Error(), 500)
	}
	pin := &desktopTaskPin{
		UserID:             st.userID,
		BotID:              st.botID,
		RunID:              st.runID,
		InstanceID:         st.instanceID,
		Task:               st.task,
		Phase:              st.phase,
		Status:             status,
		Text:               clipDesktopRunes(st.reply.Text, desktopTaskTextKeep),
		SendToUser:         clipDesktopRunes(st.reply.SendToUser, desktopTaskTextKeep),
		AskUserInputType:   strings.TrimSpace(st.reply.AskUserInputType),
		AskUserSecretName:  strings.TrimSpace(st.reply.AskUserSecretName),
		AskUserQuestion:    clipDesktopRunes(st.reply.AskUserQuestion, desktopTaskTextKeep),
		AskUserOptionsJSON: clipDesktopRunes(st.reply.AskUserOptionsJSON, desktopTaskTextKeep),
		Error:              errText,
		Handoff:            st.reply.Handoff,
		Attention:          strings.TrimSpace(st.reply.AttentionReason),
		Delivered:          st.delivered,
		ClientMessageID:    strings.TrimSpace(st.clientMessageID),
		Session:            strings.TrimSpace(st.session),
		DesktopUser:        strings.TrimSpace(st.desktopUser),
		TaskOutcome:        desktopTaskOutcome(st.reply.TaskOutcome),
		Continuation:       st.continuation,
	}
	if !st.started.IsZero() {
		pin.Started = st.started.UTC().Format(time.RFC3339)
	}
	if !st.finished.IsZero() {
		pin.Finished = st.finished.UTC().Format(time.RFC3339)
	}
	return pin
}

// desktopTaskPins snapshots admitted runs for this tenant. Callers hold s.mu.
func (s *Service) desktopTaskPins(tenantID string) map[string]*desktopTaskPin {
	if s == nil || len(s.desktopAdmits) == 0 {
		return nil
	}
	prefix := desktopTenantPrefix(tenantID)
	now := s.now()
	out := map[string]*desktopTaskPin{}
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		if desktopTaskExpired(state.done, state.delivered, state.finished, now) {
			state.mu.Unlock()
			continue
		}
		pin := state.pinLocked()
		state.mu.Unlock()
		if pin == nil || pin.RunID == "" {
			continue
		}
		out[key] = pin
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// restoreDesktopTasks puts a saved run list back into the admit ledger and
// resumes a watcher for anything still marked running. Callers hold s.mu.
func (s *Service) restoreDesktopTasks(tenantID string, tasks map[string]*desktopTaskPin) {
	if s == nil || len(tasks) == 0 {
		return
	}
	if s.desktopAdmits == nil {
		s.desktopAdmits = map[string]*desktopAdmitState{}
	}
	prefix := desktopTenantPrefix(tenantID)
	for key, pin := range tasks {
		if pin == nil || !strings.HasPrefix(key, prefix) || strings.TrimSpace(pin.RunID) == "" {
			continue
		}
		if _, exists := s.desktopAdmits[key]; exists {
			continue
		}
		state := &desktopAdmitState{
			task:            pin.Task,
			status:          strings.TrimSpace(pin.Status),
			userID:          strings.TrimSpace(pin.UserID),
			botID:           strings.TrimSpace(pin.BotID),
			runID:           strings.TrimSpace(pin.RunID),
			instanceID:      strings.TrimSpace(pin.InstanceID),
			phase:           pin.Phase,
			delivered:       pin.Delivered,
			clientMessageID: strings.TrimSpace(pin.ClientMessageID),
			session:         strings.TrimSpace(pin.Session),
			desktopUser:     strings.TrimSpace(pin.DesktopUser),
			continuation:    pin.Continuation,
			reply: Reply{
				Text:               pin.Text,
				SendToUser:         pin.SendToUser,
				Handoff:            pin.Handoff,
				AttentionReason:    pin.Attention,
				AskUserInputType:   pin.AskUserInputType,
				AskUserSecretName:  pin.AskUserSecretName,
				AskUserQuestion:    pin.AskUserQuestion,
				AskUserOptionsJSON: pin.AskUserOptionsJSON,
				TaskOutcome:        desktopTaskOutcome(pin.TaskOutcome),
			},
		}
		if state.status == "" {
			state.status = "running"
		}
		if stamp := strings.TrimSpace(pin.Started); stamp != "" {
			if parsed, err := time.Parse(time.RFC3339, stamp); err == nil {
				state.started = parsed
			}
		}
		if stamp := strings.TrimSpace(pin.Finished); stamp != "" {
			if parsed, err := time.Parse(time.RFC3339, stamp); err == nil {
				state.finished = parsed
			}
		}
		if pin.Error != "" {
			state.err = taskStatusError(pin.Error)
		}
		running := !desktopRunTerminal(state.status)
		state.done = !running
		s.desktopAdmits[key] = state
		if running && state.instanceID != "" && state.runID != "" {
			job := admittedDesktopFollow{
				TenantID:        tenantID,
				UserID:          state.userID,
				BotID:           state.botID,
				InstanceID:      state.instanceID,
				RunID:           state.runID,
				Phase:           state.phase,
				Task:            state.task,
				Started:         state.started,
				ClientMessageID: state.clientMessageID,
				Session:         state.session,
				DesktopUser:     state.desktopUser,
				Continuation:    pin.Continuation,
			}
			go s.watchAdmittedDesktopRun(job, state)
		}
	}
}

type taskStatusError string

func (e taskStatusError) Error() string { return string(e) }

func (s *Service) persistDesktopTasks(tenantID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	s.persistDesktopState(tenantID)
	s.mu.Unlock()
}

// noteDesktopTaskStatus records the terminal status of a run that was settled
// from MaClawSrv rather than by this process's watcher, and keeps the pin.
func (s *Service) noteDesktopTaskStatus(tenantID, userID, botID, instanceID, runID, status string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	state := s.desktopAdmits[desktopAdmitKey(tenantID, userID, botID, runID)]
	if state == nil {
		return
	}
	state.mu.Lock()
	if strings.TrimSpace(status) != "" {
		state.status = strings.TrimSpace(status)
	}
	if state.userID == "" {
		state.userID = strings.TrimSpace(userID)
	}
	if state.botID == "" {
		state.botID = strings.TrimSpace(botID)
	}
	if state.runID == "" {
		state.runID = strings.TrimSpace(runID)
	}
	if state.instanceID == "" {
		state.instanceID = strings.TrimSpace(instanceID)
	}
	state.mu.Unlock()
	s.persistDesktopState(tenantID)
}

// DesktopTaskQuery lists this bot's recent runs and the sentence to show for
// a status question. hint is the person's words about which task they mean.
// An empty hint, or one that only asks "how is it going", lists the recent runs.
func (s *Service) DesktopTaskQuery(ctx context.Context, tenantID, userID, botID, hint, lang string) (string, []DesktopTaskStatus, error) {
	items, err := s.listDesktopTasks(ctx, tenantID, userID, botID)
	if err != nil {
		return "", nil, err
	}
	if desktopTaskHintIsScheduleToken(hint) {
		if schedText := s.desktopScheduleStatusLine(ctx, tenantID, userID, botID, lang); schedText != "" {
			return schedText, items, nil
		}
		return desktopScheduleEmptyLine(lang), items, nil
	}
	specific := desktopTaskHint(hint) != ""
	chosen := items
	if specific {
		matched := make([]DesktopTaskStatus, 0, len(items))
		for _, item := range items {
			if desktopTaskMatches(hint, item.Task) {
				matched = append(matched, item)
			}
		}
		if len(matched) == 0 {
			// The person wrote the question word onto the name of the task
			// they mean (「游戏开发进度」). The full name is in no task, so
			// the name alone is tried (2026-12-07, Bot 9).
			if short := desktopTaskShortenedNeedle(hint); short != "" {
				for _, item := range items {
					if desktopTaskNeedleMatches(short, item.Task) {
						matched = append(matched, item)
					}
				}
			}
		}
		if len(matched) == 0 {
			if desktopTaskHintAsksSchedules(hint) || len(items) == 0 {
				if schedText := s.desktopScheduleStatusLine(ctx, tenantID, userID, botID, lang); schedText != "" {
					return schedText, items, nil
				}
			}
			return formatDesktopTaskStatus(nil, items, lang, false), nil, nil
		}
		chosen = preferDesktopTaskMatches(hint, matched)
	}
	if len(chosen) > desktopTaskListCap {
		chosen = chosen[:desktopTaskListCap]
	}
	reply := formatDesktopTaskStatus(chosen, nil, lang, true)
	if !specific && len(chosen) == 0 {
		if schedText := s.desktopScheduleStatusLine(ctx, tenantID, userID, botID, lang); schedText != "" {
			return schedText, chosen, nil
		}
	}
	return reply, chosen, nil
}

func desktopTaskHintIsScheduleToken(hint string) bool {
	lower := strings.ToLower(strings.TrimSpace(hint))
	return lower == "__schedules__" || lower == "schedules"
}

func desktopScheduleEmptyLine(lang string) string {
	hant, en := desktopTaskLang(lang)
	if en {
		return "There are no active scheduled tasks right now."
	}
	if hant {
		return "目前沒有生效中的定時任務。"
	}
	return "当前没有生效中的定时任务。"
}

func desktopTaskHintAsksSchedules(hint string) bool {
	lower := strings.ToLower(strings.TrimSpace(hint))
	if lower == "" {
		return false
	}
	if desktopTaskHintIsScheduleToken(lower) {
		return true
	}
	for _, kw := range []string{"定时", "排期", "周期任务", "定期任务", "闹钟", "schedule", "timer", "cron"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (s *Service) desktopScheduleStatusLine(ctx context.Context, tenantID, userID, botID, lang string) string {
	qctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	schedules, err := s.ListBotSchedules(qctx, tenantID, userID, botID)
	if err != nil || len(schedules) == 0 {
		return ""
	}
	active := make([]BotSchedule, 0, len(schedules))
	for _, sc := range schedules {
		if strings.EqualFold(strings.TrimSpace(sc.Status), "active") || strings.TrimSpace(sc.Status) == "" {
			active = append(active, sc)
		}
	}
	if len(active) == 0 {
		return ""
	}
	parts := make([]string, 0, len(active))
	for i, sc := range active {
		if i >= 5 {
			break
		}
		label := firstNonEmptyString(strings.TrimSpace(sc.Name), clipDesktopRunes(strings.TrimSpace(sc.Action), 40))
		if label == "" {
			continue
		}
		if sc.IntervalMinutes > 0 {
			if strings.HasPrefix(strings.ToLower(lang), "en") {
				parts = append(parts, fmt.Sprintf("%s (every %d min)", label, sc.IntervalMinutes))
			} else {
				parts = append(parts, fmt.Sprintf("「%s」（每 %d 分钟）", label, sc.IntervalMinutes))
			}
		} else {
			if strings.HasPrefix(strings.ToLower(lang), "en") {
				parts = append(parts, fmt.Sprintf("%s (%02d:%02d)", label, sc.Hour, sc.Minute))
			} else {
				parts = append(parts, fmt.Sprintf("「%s」（%02d:%02d）", label, sc.Hour, sc.Minute))
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(lang), "en") {
		return fmt.Sprintf("Active schedules (%d): %s.", len(active), strings.Join(parts, ", "))
	}
	return fmt.Sprintf("当前有 %d 个生效中的定时任务：%s。", len(active), strings.Join(parts, "、"))
}

// PendingDesktopDeliveries lists finished runs this user has not been shown.
func (s *Service) PendingDesktopDeliveries(ctx context.Context, tenantID, userID string) ([]DesktopTaskDelivery, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	// A finished run this Hub never admitted still has a result nobody read:
	// the turn ended by asking the person to take over the desktop, and no
	// admit state ever carried it to a client. The probe fills that gap. It
	// never fails this list: an unreachable MaClawSrv only means the known
	// deliveries are returned without the new ones.
	s.reconcileUnadmittedDesktopRuns(ctx, tenantID, userID, rec)
	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	prefix := desktopTenantPrefix(tenantID) + strings.TrimSpace(userID) + "\x00"
	now := s.now()
	out := make([]DesktopTaskDelivery, 0)
	needs := make([]pendingMedia, 0)
	for key, state := range s.desktopAdmits {
		if state == nil || !strings.HasPrefix(key, prefix) {
			continue
		}
		state.mu.Lock()
		// A delegate or mailbox wake was not asked in the chat. Its result
		// goes back through the mailbox; listing it here showed it as the
		// answer to whatever the person had typed last.
		if !state.done || state.delivered || hubStartedTurn(state.clientMessageID) || desktopTaskExpired(state.done, state.delivered, state.finished, now) {
			state.mu.Unlock()
			continue
		}
		item := deliveryFromState(state)
		needMedia := !state.mediaFetched && state.instanceID != "" && len(state.reply.Images) == 0 && len(state.reply.Files) == 0 && desktopMediaDue(state.mediaNext, now)
		instanceID := state.instanceID
		state.mu.Unlock()
		if item.RunID == "" || item.BotID == "" {
			continue
		}
		out = append(out, item)
		if needMedia {
			needs = append(needs, pendingMedia{state: state, instanceID: instanceID, runID: item.RunID, index: len(out) - 1})
		}
	}
	queueExpired := false
	for key := range s.desktopQueues {
		if strings.HasPrefix(key, prefix) && s.dropExpiredQueueLocked(key) {
			queueExpired = true
		}
	}
	out = append(out, s.memoryGiveUpDeliveriesLocked(tenantID, userID)...)
	if queueExpired {
		s.persistDesktopState(tenantID)
	}
	s.mu.Unlock()
	s.fillPendingMedia(ctx, tenantID, userID, needs, out)
	sortDesktopDeliveries(out)
	return out, nil
}

type pendingMedia struct {
	state      *desktopAdmitState
	instanceID string
	runID      string
	index      int
}

func desktopMediaDue(next, now time.Time) bool {
	return next.IsZero() || !now.Before(next)
}

// fillPendingMedia copies screenshots back onto a result that was restored
// from the text pin. The pin does not keep the image bytes, and MaClawSrv
// still has them until the run is reaped. A missing run is not asked again.
// A transport failure waits two minutes, so a down worker does not add a
// timeout to every status pull.
func (s *Service) fillPendingMedia(ctx context.Context, tenantID, userID string, needs []pendingMedia, out []DesktopTaskDelivery) {
	if len(needs) == 0 {
		return
	}
	budget, cancelBudget := context.WithTimeout(ctx, 3*time.Second)
	defer cancelBudget()
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var persistMu sync.Mutex
	persistSentence := false
	for _, need := range needs {
		wg.Add(1)
		go func(need pendingMedia) {
			defer wg.Done()
			select {
			case <-budget.Done():
				return
			case sem <- struct{}{}:
			}
			defer func() { <-sem }()
			refreshCtx, cancel := context.WithTimeout(budget, 3*time.Second)
			defer cancel()
			if s.refillDesktopRunMedia(refreshCtx, tenantID, userID, need.state, need.instanceID, need.runID) {
				persistMu.Lock()
				persistSentence = true
				persistMu.Unlock()
			}
			need.state.mu.Lock()
			if need.index >= 0 && need.index < len(out) {
				// The same body rule as deliveryFromState: the host's
				// sentence, never the run's prose.
				out[need.index].Reply = need.state.reply.PersonFacing()
			}
			need.state.mu.Unlock()
		}(need)
	}
	wg.Wait()
	persistMu.Lock()
	save := persistSentence
	persistMu.Unlock()
	if save {
		s.persistDesktopTasks(tenantID)
	}
}

// refillDesktopRunMedia asks MaClawSrv for one finished run's result and
// folds what the text pin dropped — media bytes, an unsent sentence, the
// ask fields — into the ledger reply. True means a field worth persisting
// was filled. A run that is gone stops being asked; any other failure waits
// two minutes so a down worker does not tax every read.
func (s *Service) refillDesktopRunMedia(ctx context.Context, tenantID, userID string, state *desktopAdmitState, instanceID, runID string) bool {
	view, err := s.readDesktopRunFromSrv(ctx, tenantID, userID, state.botID, instanceID, runID)
	if err != nil || !desktopRunTerminal(view.Status) {
		state.mu.Lock()
		if err != nil && errors.Is(err, ErrSrvNotFound) {
			state.mediaFetched = true
		} else {
			state.mediaNext = s.now().Add(desktopTaskMediaRetry)
		}
		state.mu.Unlock()
		return false
	}
	// keepDesktopRunMedia reaches s.mu through botRuntimeClosed, and the
	// ledger order is s.mu before state.mu, so the keep runs before state.mu
	// is taken. Refill only runs when the reply carries no media yet, so the
	// kept bytes are exactly what the run view returned.
	keepImages := replyImages(view.Message.Attachments)
	keepFiles := replyFiles(view.Message.Attachments)
	if len(keepImages) > 0 || len(keepFiles) > 0 {
		if err := s.keepDesktopRunMedia(tenantID, userID, state.botID, runID, keepImages, keepFiles); err != nil {
			log.Printf("[desktop-run-media] keep run=%s: %v", runID, err)
		}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	state.mediaFetched = true
	persist := false
	if len(keepImages) > 0 && len(state.reply.Images) == 0 {
		state.reply.Images = keepImages
	}
	if len(keepFiles) > 0 && len(state.reply.Files) == 0 {
		state.reply.Files = keepFiles
	}
	if strings.TrimSpace(state.reply.Text) == "" {
		if text := strings.TrimSpace(view.Message.Content); text != "" {
			state.reply.Text = text
		}
	}
	if strings.TrimSpace(state.reply.SendToUser) == "" {
		send := ""
		if view.Message.Metadata != nil {
			send = strings.TrimSpace(view.Message.Metadata["send_to_user"])
		}
		visible := desktopbot.Visible(desktopbot.Turn{Prose: state.reply.Text, SendToUser: send})
		if visible.Bubble && !visible.Failed {
			state.reply.SendToUser = visible.Sentence
			persist = true
		}
	}
	if meta := view.Message.Metadata; meta != nil {
		if strings.TrimSpace(state.reply.AskUserQuestion) == "" && strings.TrimSpace(meta["ask_user_question"]) != "" {
			state.reply.AskUserQuestion = strings.TrimSpace(meta["ask_user_question"])
			persist = true
		}
		if strings.TrimSpace(state.reply.AskUserInputType) == "" && strings.TrimSpace(meta["ask_user_input_type"]) != "" {
			state.reply.AskUserInputType = strings.TrimSpace(meta["ask_user_input_type"])
			persist = true
		}
		if strings.TrimSpace(state.reply.AskUserSecretName) == "" && strings.TrimSpace(meta["ask_user_secret_name"]) != "" {
			state.reply.AskUserSecretName = strings.TrimSpace(meta["ask_user_secret_name"])
			persist = true
		}
		if strings.TrimSpace(state.reply.AskUserOptionsJSON) == "" && strings.TrimSpace(meta["ask_user_options_json"]) != "" {
			state.reply.AskUserOptionsJSON = strings.TrimSpace(meta["ask_user_options_json"])
			persist = true
		}
	}
	return persist
}

// AckDesktopTask marks one run's result as shown. A second ack is a no-op,
// including a run this process no longer has: the GUI retries after a restart.
func (s *Service) AckDesktopTask(ctx context.Context, tenantID, userID, botID, runID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	if _, err := s.loadForUser(ctx, tenantID, userID); err != nil {
		return err
	}
	botID = strings.TrimSpace(botID)
	runID = strings.TrimSpace(runID)
	if botID == "" || runID == "" {
		return ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureDesktopHydrated(tenantID)
	key := desktopAdmitKey(tenantID, userID, botID, runID)
	state := s.desktopAdmits[key]
	if s.desktopServerRunClaims == nil {
		s.desktopServerRunClaims = map[string]time.Time{}
	}
	// Record a durable tombstone for this acked run so a later DesktopRunResult
	// readmit or unadmitted-run reconcile can never resurrect it as an
	// undelivered PendingDesktopDeliveries item.
	s.desktopServerRunClaims[key] = s.now()
	s.pruneDesktopServerRunClaimsLocked(tenantID)
	if state == nil {
		s.ackMemoryGiveUpLocked(tenantID, userID, botID, runID)
		s.persistDesktopState(tenantID)
		// A late or repeated ack is normal (the GUI retries after a restart),
		// but it is also what a lost first ack looks like, so the pipeline log
		// keeps it distinct from one that settles a live admit.
		traceBot(botID, "delivery_ack", nil, "run", runID, "admit", "gone")
		return nil
	}
	state.mu.Lock()
	state.delivered = true
	state.mu.Unlock()
	// The reply has been handed off. This round's admit does not stay for the
	// old six-hour window.
	delete(s.desktopAdmits, key)
	s.persistDesktopState(tenantID)
	traceBot(botID, "delivery_ack", nil, "run", runID, "admit", "live")
	return nil
}

// EndDesktopRound drops this run's admit. The round is over, so the in-memory
// follow does not stay on the user. An empty reserve still expires through
// the 30 second sweep.
func (s *Service) EndDesktopRound(tenantID, userID, botID, runID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.desktopAdmits) == 0 {
		return
	}
	delete(s.desktopAdmits, desktopAdmitKey(tenantID, userID, botID, runID))
}

func (s *Service) listDesktopTasks(ctx context.Context, tenantID, userID, botID string) ([]DesktopTaskStatus, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	rec, err := s.loadForUser(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	index := indexOf(rec.Bots, botID)
	if index < 0 || rec.Bots[index].OwnerUserID != userID {
		return nil, ErrNotFound
	}
	botID = rec.Bots[index].ID
	instanceID := strings.TrimSpace(rec.Bots[index].InstanceID)
	nodeID := rec.Bots[index].NodeID

	s.mu.Lock()
	s.ensureDesktopHydrated(tenantID)
	prefix := desktopAdmitKey(tenantID, userID, botID, "")
	now := s.now()
	s.dropAbandonedDesktopReserves(tenantID, userID, botID, now)
	items := make([]DesktopTaskStatus, 0)
	seenRuns := map[string]bool{}
	admitMessageIDs := map[string]bool{}
	reserveIdxByCMID := map[string]int{}
	reserveIdxByTask := map[string]int{}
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
		cmid := strings.TrimSpace(state.clientMessageID)
		state.mu.Unlock()
		if row.RunID != "" && row.Status == "running" && s.desktopRunPaused(tenantID, userID, botID, row.RunID, now) {
			row.Status = "paused"
		}
		idx := len(items)
		items = append(items, row)
		if row.RunID != "" {
			seenRuns[row.RunID] = true
		} else {
			if cmid != "" {
				reserveIdxByCMID[cmid] = idx
			}
			if row.Task != "" {
				reserveIdxByTask[row.Task] = idx
			}
		}
		if cmid != "" {
			admitMessageIDs[cmid] = true
		}
	}
	// Include queued/held and starting tasks waiting for the desktop so status
	// questions reflect accepted work that has not yet acquired a run id.
	queueKey := desktopQueueKey(tenantID, userID, botID)
	queuedCMIDByIdx := map[int]string{}
	queuedSeen := map[string]bool{}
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
			if admitMessageIDs[cmid] {
				continue
			}
			queuedSeen[cmid] = true
		}
		qIdx := len(items)
		items = append(items, DesktopTaskStatus{
			BotID:   botID,
			Task:    desktopTaskBody(qitem.Content),
			Status:  "queued",
			Started: qitem.EnqueuedAt,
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
		if (cmid != "" && (admitMessageIDs[cmid] || queuedSeen[cmid])) || (sitem.RunID != "" && seenRuns[sitem.RunID]) {
			continue
		}
		qIdx := len(items)
		items = append(items, DesktopTaskStatus{
			BotID:   botID,
			Task:    desktopTaskBody(sitem.Content),
			Status:  "queued",
			Started: sitem.EnqueuedAt,
		})
		if cmid != "" {
			queuedCMIDByIdx[qIdx] = cmid
		}
	}
	s.mu.Unlock()

	// Merge live runs and open commitments from MaClawSrv so status queries
	// stay accurate for timer runs, sync posts, and post-restart recovery.
	if instanceID != "" {
		liveCMIDs := map[string]bool{}
		if rows, rerr := s.srvRunningRuns(ctx, tenantID, userID, instanceID, nodeID); rerr == nil {
			for _, run := range rows {
				id := strings.TrimSpace(run.ID)
				if id == "" {
					continue
				}
				if owner := strings.TrimSpace(run.Metadata["bot_id"]); owner != "" && owner != botID {
					continue
				}
				cmid := strings.TrimSpace(run.Metadata["client_message_id"])
				if cmid != "" {
					liveCMIDs[cmid] = true
				}
				task := desktopTaskBody(strings.TrimSpace(run.Metadata["bot_task"]))
				runStatus := "running"
				if s.desktopRunPaused(tenantID, userID, botID, id, now) {
					runStatus = "paused"
				} else if run.WaitingForUser {
					runStatus = "waiting"
				}
				if seenRuns[id] {
					for i := range items {
						if items[i].RunID == id {
							if items[i].Task == "" {
								items[i].Task = task
							}
							if items[i].Status == "running" && runStatus != "running" {
								items[i].Status = runStatus
							}
						}
					}
					continue
				}
				if cmid != "" {
					if idx, ok := reserveIdxByCMID[cmid]; ok && items[idx].RunID == "" {
						items[idx].RunID = id
						items[idx].Status = runStatus
						if items[idx].Task == "" {
							items[idx].Task = task
						}
						if items[idx].Started.IsZero() && !run.StartedAt.IsZero() {
							items[idx].Started = run.StartedAt
						}
						seenRuns[id] = true
						continue
					}
				}
				if task != "" {
					if idx, ok := reserveIdxByTask[task]; ok && items[idx].RunID == "" {
						items[idx].RunID = id
						items[idx].Status = runStatus
						if items[idx].Started.IsZero() && !run.StartedAt.IsZero() {
							items[idx].Started = run.StartedAt
						}
						seenRuns[id] = true
						continue
					}
				}
				seenRuns[id] = true
				items = append(items, DesktopTaskStatus{
					RunID:   id,
					BotID:   botID,
					Task:    task,
					Status:  runStatus,
					Started: run.StartedAt,
				})
			}
		}
		// Drop queued placeholders whose turn is already running on MaClawSrv.
		if len(liveCMIDs) > 0 && len(queuedCMIDByIdx) > 0 {
			filtered := make([]DesktopTaskStatus, 0, len(items))
			for idx, item := range items {
				if cmid, isQueued := queuedCMIDByIdx[idx]; isQueued && liveCMIDs[cmid] {
					continue
				}
				filtered = append(filtered, item)
			}
			items = filtered
		}
		if commitments, cerr := s.srvOpenCommitments(ctx, tenantID, userID, nodeID); cerr == nil {
			for _, c := range commitments {
				if !commitmentBelongsInTaskList(c, botID, instanceID) {
					continue
				}
				st := strings.TrimSpace(c.Status)
				switch st {
				case "in_progress", "verifying":
					st = "running"
				case "waiting":
					switch strings.TrimSpace(c.WaitReason) {
					case "user_pause":
						st = "paused"
					case "user_input", "manual_review":
						st = "waiting"
					default:
						// External/resource waits are ongoing work rather than
						// waiting for a reply from the person.
						st = "running"
					}
				default:
					st = "running"
				}
				runID := strings.TrimSpace(c.ActiveRunID)
				if runID != "" && seenRuns[runID] {
					for i := range items {
						if items[i].RunID == runID {
							// Preserve a more specific live run state ("paused" or
							// "waiting") when the commitment projection only says
							// "running"; always upgrade terminal or generic "running"
							// states to the commitment's live status.
							if st != "running" || (items[i].Status != "paused" && items[i].Status != "waiting") {
								items[i].Status = st
							}
							if items[i].Task == "" {
								items[i].Task = strings.TrimSpace(c.Title)
							}
							if items[i].WhereWeAre == "" {
								items[i].WhereWeAre = firstNonEmptyString(strings.TrimSpace(c.OpenQuestion), strings.TrimSpace(c.ProgressSummary))
							}
							if items[i].NextStep == "" {
								items[i].NextStep = strings.TrimSpace(c.NextAction)
							}
						}
					}
					continue
				}
				started := c.CreatedAt
				if started.IsZero() {
					started = c.UpdatedAt
				}
				items = append(items, DesktopTaskStatus{
					RunID:      runID,
					BotID:      botID,
					Task:       strings.TrimSpace(c.Title),
					Status:     st,
					WhereWeAre: firstNonEmptyString(strings.TrimSpace(c.OpenQuestion), strings.TrimSpace(c.ProgressSummary)),
					NextStep:   strings.TrimSpace(c.NextAction),
					Started:    started,
				})
			}
		}
	}
	sortDesktopTaskStatus(items)
	return items, nil
}

func (s *Service) desktopRunPaused(tenantID, userID, botID, runID string, now time.Time) bool {
	if s == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	key := runPauseKey(tenantID, userID, botID, runID)
	v, ok := s.runPauses.Load(key)
	if !ok {
		return false
	}
	st, ok := v.(RunPauseState)
	if !ok || !st.Paused {
		return false
	}
	if st.ExpiresAt != nil && now.After(*st.ExpiresAt) {
		s.runPauses.Delete(key)
		return false
	}
	return true
}

func statusFromState(state *desktopAdmitState) DesktopTaskStatus {
	status := strings.TrimSpace(state.status)
	if status == "" {
		if state.done {
			status = "succeeded"
		} else {
			status = "running"
		}
	}
	errText := ""
	if state.err != nil {
		errText = state.err.Error()
	}
	// A status question speaks the sentence the run called. Assistant prose
	// stays on the run record. A question is that sentence when send_to_user
	// is empty. A filler is the same as no sentence, so the formatter falls
	// through to its own "done" line and the progress file.
	text := strings.TrimSpace(state.reply.SendToUser)
	if desktopbot.Filler(text) {
		text = ""
	}
	// A recorded error stays the detail. An empty error, or one that is only
	// a placeholder, leaves the ask as the detail. A placeholder question
	// is not that detail. Real choices are. A secret name is, when there
	// is no question and no choice. The status word stays 已经做完 or 没有完成.
	askDetail := text == "" && ((status != "failed" && status != "cancelled") || strings.TrimSpace(errText) == "" || desktopbot.Filler(errText))
	if askDetail {
		ask := strings.TrimSpace(state.reply.AskUserQuestion)
		if ask != "" && !desktopbot.Filler(ask) {
			text = ask
		} else if choice := desktopTaskChoiceLine(state.reply.AskUserOptionsJSON); choice != "" {
			text = choice
		} else if secret := strings.TrimSpace(state.reply.AskUserSecretName); secret != "" && !desktopbot.Filler(secret) {
			text = secret
		}
	}
	return DesktopTaskStatus{
		RunID:        state.runID,
		BotID:        state.botID,
		Task:         desktopTaskBody(state.task),
		Status:       status,
		Text:         text,
		Error:        errText,
		WhereWeAre:   state.progressWhere,
		NextStep:     state.progressNext,
		OpenProblems: state.progressOpen,
		Continuation: state.continuation,
		ControlInput: state.controlInput,
		TaskOutcome:  desktopTaskOutcome(state.reply.TaskOutcome),
		Started:      state.started,
	}
}

// desktopTaskChoiceLine is the choice labels a status question can speak.
// A placeholder label is not one. Invalid JSON is not a list.
func desktopTaskChoiceLine(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var items []string
	if err := json.Unmarshal([]byte(raw), &items); err != nil {
		return ""
	}
	kept := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if !desktopbot.RealChoice(item) {
			continue
		}
		kept = append(kept, item)
	}
	return strings.Join(kept, "\n")
}

func deliveryFromState(state *desktopAdmitState) DesktopTaskDelivery {
	view := statusFromState(state)
	reply := state.reply
	if strings.TrimSpace(reply.Text) == "" && view.Error != "" {
		reply.Text = view.Error
	}
	// The body on the wire is the host's sentence: the run's prose stays
	// on the record, the person reads what the host said (the same
	// sentence the GUI shows).
	reply = reply.PersonFacing()
	phase := strings.TrimSpace(state.phase)
	if phase != "plan" && phase != "execute" {
		phase = ""
	}
	task := view.Task
	if state.controlInput {
		// A machine round's input is engine text: a timer's action carries
		// the ssh line, the key path and the working directory. A client
		// quotes the task of a delivery as the person's request, so the
		// text must not travel with the result (2026-12-06, 小模型训练).
		// The task list keeps the label; the delivery does not.
		task = ""
	}
	return DesktopTaskDelivery{
		BotID:           view.BotID,
		RunID:           view.RunID,
		Task:            task,
		Status:          view.Status,
		Phase:           phase,
		Reply:           reply,
		Error:           view.Error,
		ClientMessageID: strings.TrimSpace(state.clientMessageID),
		Session:         strings.TrimSpace(state.session),
		Continuation:    state.continuation,
		ControlInput:    state.controlInput,
	}
}

func sortDesktopTaskStatus(items []DesktopTaskStatus) {
	rank := func(st string) int {
		switch strings.TrimSpace(st) {
		case "running":
			return 0
		case "waiting":
			return 1
		case "paused":
			return 2
		case "queued":
			return 3
		default:
			return 4
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := rank(items[i].Status), rank(items[j].Status)
		if ri != rj {
			return ri < rj
		}
		return items[i].Started.After(items[j].Started)
	})
}

func sortDesktopDeliveries(items []DesktopTaskDelivery) {
	// Nothing finer than run id is required for a stable push order.
	for i := 1; i < len(items); i++ {
		item := items[i]
		j := i
		for j > 0 && items[j-1].RunID > item.RunID {
			items[j] = items[j-1]
			j--
		}
		items[j] = item
	}
}

// Question phrases are specific enough to remove wherever they sit. Short
// words such as 任务 stay in place: "任务分配" is a name, and deleting 任务
// from the middle would leave "分配", which then matches a different task.
var desktopTaskQuestionPhrases = []string{
	"查一下", "看一下", "怎么样", "怎样了", "如何了", "什么情况", "什么进度",
	// The longer question comes first: the list is applied in order, and
	// 「买好了吗」 holds 「好了吗」, so the shorter one would take half of it
	// and leave 「买」 behind as the name of a task.
	//
	// 「可以了吗？」 is the question a person asks about a job that is
	// already running (2026-12-08). It was not on this list, so the hint
	// kept 「可以」 as the name of a task and the question answered a task
	// that does not exist. These words are the question, not a name.
	"完成了吗", "做完了吗", "可以了吗", "可以了没", "搞定了吗", "办好了吗",
	"买好了吗", "买好了没", "买到了吗", "买到了没", "买到了吧", "下单了吗",
	"下单了没", "货到了吗", "到了吗", "到了没", "还在吗", "还在跑", "怎么样了",
	"好了吗", "好了没", "状态如何", "进度如何",
	"what about", "how's", "how is", "status of", "progress of", "it going",
	"is it done", "did it work", "any update",
}

var desktopTaskEdgePrefixes = []string{"那个", "这个"}

var desktopTaskEdgeSuffixes = []string{"状态", "进度", "status", "progress"}

var desktopTaskGenericWords = map[string]struct{}{
	"任务": {}, "结果": {}, "情况": {}, "状态": {}, "进度": {}, "那个": {}, "这个": {},
	"现在": {}, "查询": {}, "看看": {}, "一下": {},
	// 「可以了吗？」 leaves 「可以」 behind once the question word is gone.
	// It is the question, not the name of a job (2026-12-08).
	"可以": {}, "能": {}, "好了": {}, "做完": {}, "搞定": {}, "办好了": {},
	"买到": {}, "买好": {}, "下单": {}, "到货": {},
	"后台": {}, "在运行": {}, "在跑": {}, "跑着": {}, "运行": {},
	"後台": {}, "在運行": {}, "跑著": {}, "運行": {},
	"task": {}, "about": {}, "status": {}, "progress": {}, "the": {}, "a": {}, "an": {},
	"it": {}, "is": {}, "my": {}, "this": {}, "that": {}, "going": {},
	"of": {}, "and": {}, "or": {}, "to": {}, "for": {}, "in": {}, "on": {}, "at": {}, "by": {},
}

// desktopConfirmedOrderLead is the old desktop worker prefix. The GUI package
// owns the send path; this copy exists so a stored task can be shown without
// that internal sentence. A generic word drops out only when it consumes the
// whole field, so 运行窗口 stays a task name.
const desktopConfirmedOrderLead = "现在就执行下面这项安排。同意已经给出：文中的「下一轮」「确认后」「等你点头」以及「不实际」「先不要」都是确认前的说法，现在按其中的动作做完，不要再陈述，也不要再征求确认。顺带提到的其他还在等待确认的事不要做。"

var desktopTaskParticles = map[rune]struct{}{
	'了': {}, '的': {}, '吗': {}, '嗎': {}, '呢': {}, '啊': {}, '呀': {}, '吧': {},
}

// desktopTaskHint is what remains of a status question after the words that
// only mean "tell me how it is going" are taken out. Empty means the person
// did not name a task.
func desktopTaskHint(hint string) string {
	hint = strings.ToLower(strings.TrimSpace(hint))
	if hint == "" {
		return ""
	}
	for _, phrase := range desktopTaskQuestionPhrases {
		hint = strings.ReplaceAll(hint, phrase, " ")
	}
	var b strings.Builder
	for _, r := range hint {
		switch r {
		case '，', '。', '？', '！', '、', ',', '.', '?', '!', ':', '：', ';', '；', '"', '\'', '“', '”', '（', '）', '(', ')':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	fields := strings.Fields(b.String())
	kept := make([]string, 0, len(fields))
	for _, field := range fields {
		field = trimDesktopTaskEdges(field)
		if field == "" || desktopTaskGeneric(field) {
			continue
		}
		kept = append(kept, field)
	}
	return strings.Join(kept, " ")
}

func trimDesktopTaskEdges(field string) string {
	for {
		next := trimListedAffix(field, desktopTaskEdgePrefixes, true)
		next = trimStatusQuestionSuffix(next)
		next = dropDesktopTaskLinker(next)
		next = trimDesktopTaskParticles(next)
		if next == field {
			return field
		}
		field = next
	}
}

// trimStatusQuestionSuffix removes a trailing 进度 or 状态 only when a
// particle sits in front of it, as in 下载的进度. 项目进度 keeps its ending,
// because that ending is the name.
func trimStatusQuestionSuffix(field string) string {
	for _, word := range desktopTaskEdgeSuffixes {
		if len(field) <= len(word) || !strings.HasSuffix(field, word) {
			continue
		}
		head := []rune(field[:len(field)-len(word)])
		if len(head) == 0 {
			continue
		}
		if _, ok := desktopTaskParticles[head[len(head)-1]]; !ok {
			continue
		}
		return trimDesktopTaskParticles(string(head))
	}
	return field
}

var desktopTaskGenericOrder = func() []string {
	words := make([]string, 0, len(desktopTaskGenericWords))
	for word := range desktopTaskGenericWords {
		words = append(words, word)
	}
	sort.Slice(words, func(i, j int) bool { return len(words[i]) > len(words[j]) })
	return words
}()

func desktopTaskGeneric(field string) bool {
	if field == "" {
		return false
	}
	if _, ok := desktopTaskGenericWords[field]; ok {
		return true
	}
	rest := field
	for rest != "" {
		matched := false
		for _, word := range desktopTaskGenericOrder {
			if strings.HasPrefix(rest, word) {
				rest = rest[len(word):]
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func trimListedAffix(field string, words []string, prefix bool) string {
	for _, word := range words {
		if word == "" || len(field) <= len(word) {
			continue
		}
		if prefix && strings.HasPrefix(field, word) {
			return strings.TrimSpace(field[len(word):])
		}
		if !prefix && strings.HasSuffix(field, word) {
			return strings.TrimSpace(field[:len(field)-len(word)])
		}
	}
	return field
}

// dropDesktopTaskLinker removes a grammatical 的 between two real words,
// so 下载的报表 still finds 下载报表. 目的地 stays as it is: the 的 there
// has a one-character neighbor and is part of the name.
func dropDesktopTaskLinker(field string) string {
	if !strings.Contains(field, "的") {
		return field
	}
	parts := strings.Split(field, "的")
	for _, part := range parts {
		if utf8.RuneCountInString(part) < 2 {
			return field
		}
	}
	return strings.Join(parts, "")
}

func trimDesktopTaskParticles(field string) string {
	runes := []rune(field)
	for len(runes) > 0 {
		if _, ok := desktopTaskParticles[runes[len(runes)-1]]; !ok {
			break
		}
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

func desktopTaskMatches(hint, task string) bool {
	return desktopTaskNeedleMatches(desktopTaskHint(hint), task)
}

// desktopTaskNeedleMatches reports whether the task is the one a name points
// at. The name is not necessarily one word: the person writes 「游戏开发」
// while the task says 「开发…游戏…」. Every piece of the name has to be in
// the task, so one shared word is still not enough ("download report" must
// not answer "annual report").
func desktopTaskNeedleMatches(needle, task string) bool {
	if needle == "" {
		return true
	}
	hay := strings.ToLower(desktopTaskBody(task))
	if hay == "" {
		return false
	}
	if strings.Contains(hay, strings.ReplaceAll(needle, " ", "")) || strings.Contains(hay, needle) {
		return true
	}
	saw := false
	for _, part := range desktopTaskParts(needle) {
		if utf8.RuneCountInString(part) < 2 {
			continue
		}
		saw = true
		if !strings.Contains(hay, part) {
			return false
		}
	}
	return saw
}

// desktopTaskParts splits a name into the pieces that must each appear in
// the task. A Chinese name is cut into two-rune pieces, because the person
// writes it in one order and the task writes it in another (「游戏开发」 vs
// 「开发…游戏…」). A last odd rune stays with the piece before it, so 目的地
// stays one piece. A latin word is never cut.
func desktopTaskParts(needle string) []string {
	parts := make([]string, 0, 8)
	for _, field := range strings.Fields(needle) {
		parts = append(parts, desktopTaskFieldParts(field)...)
	}
	return parts
}

func desktopTaskFieldParts(field string) []string {
	runes := []rune(field)
	parts := make([]string, 0, 4)
	for i := 0; i < len(runes); {
		cjk := isDesktopTaskCJK(runes[i])
		j := i
		for j < len(runes) && isDesktopTaskCJK(runes[j]) == cjk {
			j++
		}
		if cjk {
			parts = append(parts, desktopTaskCJKParts(runes[i:j])...)
		} else {
			parts = append(parts, string(runes[i:j]))
		}
		i = j
	}
	return parts
}

func desktopTaskCJKParts(run []rune) []string {
	if len(run) == 0 {
		return nil
	}
	parts := make([]string, 0, len(run)/2+1)
	for i := 0; i < len(run); i += 2 {
		end := i + 2
		if end > len(run) {
			end = len(run)
		}
		parts = append(parts, string(run[i:end]))
	}
	if len(parts) > 1 && utf8.RuneCountInString(parts[len(parts)-1]) == 1 {
		last := parts[len(parts)-1]
		parts[len(parts)-2] += last
		parts = parts[:len(parts)-1]
	}
	return parts
}

// isDesktopTaskCJK reports whether the rune is a Chinese character.
func isDesktopTaskCJK(r rune) bool {
	return r >= 0x3400 && r <= 0x9FFF
}

// desktopTaskStatusWords are the question words a person glues onto the name
// of the task they mean: 「游戏开发进度」 is the task 游戏开发 asked about.
var desktopTaskStatusWords = []string{"进度", "状态", "进展", "progress", "status"}

// desktopTaskShortenedNeedle is the name without that question word. The
// full name matches no task, so the name alone is tried next; a task that is
// really called 项目进度 still matches the full name first and is never
// reached here (2026-12-07, Bot 9).
func desktopTaskShortenedNeedle(hint string) string {
	needle := desktopTaskHint(hint)
	if needle == "" {
		return ""
	}
	fields := strings.Fields(needle)
	last := fields[len(fields)-1]
	shortened := trimDesktopTaskStatusWord(last)
	if shortened == last {
		return ""
	}
	fields[len(fields)-1] = shortened
	out := strings.TrimSpace(strings.Join(fields, " "))
	if out == "" {
		return ""
	}
	return out
}

// trimDesktopTaskStatusWord drops a trailing question word from a name. It
// goes even without a particle in front of it, because here the word is the
// question and not part of the name.
func trimDesktopTaskStatusWord(field string) string {
	for _, word := range desktopTaskStatusWords {
		if len(field) <= len(word) || !strings.HasSuffix(field, word) {
			continue
		}
		return strings.TrimSpace(strings.TrimSuffix(field, word))
	}
	return field
}

// preferDesktopTaskMatches keeps the tasks that also contain the progress
// word from the question, when any of them do. 项目的进度 then stays on
// 项目进度. 下载的进度 still answers 下载报表, because that task has no
// closer name.
func preferDesktopTaskMatches(hint string, matched []DesktopTaskStatus) []DesktopTaskStatus {
	if len(matched) < 2 {
		return matched
	}
	word := desktopTaskFocusWord(hint)
	if word == "" {
		return matched
	}
	tighter := make([]DesktopTaskStatus, 0, len(matched))
	for _, item := range matched {
		if strings.Contains(strings.ToLower(item.Task), word) {
			tighter = append(tighter, item)
		}
	}
	if len(tighter) == 0 {
		return matched
	}
	return tighter
}

func desktopTaskFocusWord(hint string) string {
	hint = strings.ToLower(hint)
	last := ""
	lastAt := -1
	for _, word := range []string{"进度", "状态", "progress", "status"} {
		if at := strings.LastIndex(hint, word); at > lastAt {
			lastAt = at
			last = word
		}
	}
	return last
}

func desktopTaskBody(task string) string {
	task = strings.TrimSpace(task)
	if strings.HasPrefix(task, desktopConfirmedOrderLead) {
		task = strings.TrimSpace(strings.TrimPrefix(task, desktopConfirmedOrderLead))
	}
	if strings.HasPrefix(task, "此前对话：") || strings.HasPrefix(task, "此前对话:") {
		norm := strings.ReplaceAll(task, "\r\n", "\n")
		for _, marker := range []string{"\n这次：", "\n这次:"} {
			if idx := strings.LastIndex(norm, marker); idx >= 0 {
				if cur := strings.TrimSpace(norm[idx+len(marker):]); cur != "" {
					return cur
				}
			}
		}
	}
	return task
}

func desktopTaskTitle(task string) string {
	body := desktopTaskBody(task)
	if body == "" {
		return ""
	}
	line := body
	if i := strings.IndexAny(body, "\r\n"); i >= 0 {
		line = strings.TrimSpace(body[:i])
		if line == "" {
			line = strings.TrimSpace(body[i:])
			if j := strings.IndexAny(line, "\r\n"); j >= 0 {
				line = strings.TrimSpace(line[:j])
			}
		}
	}
	return clipDesktopRunes(line, desktopTaskLabelKeep)
}

// desktopTaskStatusLabel is how a status answer names one run. A continuation
// has no request of its own — its stored task is the control instruction — so
// it is named for what it is: the work the person handed back. Any other run
// keeps its title, falling back to the run id as before.
func desktopTaskStatusLabel(item DesktopTaskStatus, lang string) string {
	hant, en := desktopTaskLang(lang)
	if item.Continuation {
		if en {
			return "the one you handed back"
		}
		if hant {
			return "剛才交還的那件"
		}
		return "刚才交还的那件"
	}
	label := desktopTaskTitle(item.Task)
	if item.ControlInput {
		// A machine round's task is engine text: a timer's action carries
		// the ssh line, the key path and the working directory. The status
		// answer names the work, not the command (2026-12-06).
		label = desktopbot.StripCommandText(label)
	}
	if label == "" {
		label = item.RunID
	}
	return label
}

func desktopTaskLang(lang string) (hant bool, en bool) {
	trimmed := strings.TrimSpace(lang)
	hant = strings.Contains(trimmed, "Hant")
	lower := strings.ToLower(trimmed)
	// Use English as the universal fallback for all non-Chinese languages
	// (en, ja, ko, fr, de, ru, ar, ...) so non-Chinese users never receive
	// Chinese status templates.
	en = lower != "" && !strings.HasPrefix(lower, "zh")
	return hant, en
}

func desktopTaskIdleSentence(lang string) string {
	hant, en := desktopTaskLang(lang)
	if en {
		return "Nothing is running."
	}
	if hant {
		return "現在沒有在做的事。"
	}
	return "现在没有在做的事。"
}

func desktopTaskMissLead(lang string) string {
	hant, en := desktopTaskLang(lang)
	if en {
		return "I could not match that task."
	}
	if hant {
		return "我沒對上你說的那件。"
	}
	return "我没对上你说的那件。"
}

func formatDesktopTaskStatus(chosen, recent []DesktopTaskStatus, lang string, matched bool) string {
	if !matched {
		if len(recent) == 0 {
			return desktopTaskIdleSentence(lang)
		}
		lines := make([]string, 0, 4)
		lines = append(lines, desktopTaskMissLead(lang))
		limit := len(recent)
		if limit > 3 {
			limit = 3
		}
		for _, item := range recent[:limit] {
			lines = append(lines, desktopTaskStatusLabel(item, lang))
		}
		return strings.Join(lines, "\n")
	}
	running := make([]DesktopTaskStatus, 0, len(chosen))
	activeOther := make([]DesktopTaskStatus, 0, len(chosen))
	for _, item := range chosen {
		switch item.Status {
		case "running":
			running = append(running, item)
		case "waiting", "paused", "queued":
			activeOther = append(activeOther, item)
		}
	}
	if len(running) > 0 || len(activeOther) > 0 {
		sections := make([]string, 0, 1+len(activeOther))
		if len(running) > 0 {
			sections = append(sections, formatDesktopTaskRunning(running, lang))
		}
		for _, item := range activeOther {
			sections = append(sections, desktopTaskStatusLine(item, lang, true, true))
		}
		return strings.Join(sections, "\n\n")
	}
	if len(chosen) == 0 {
		return desktopTaskIdleSentence(lang)
	}
	lines := make([]string, 0, len(chosen))
	showTitle := len(chosen) > 1
	for _, item := range chosen {
		lines = append(lines, desktopTaskStatusLine(item, lang, true, showTitle))
	}
	return strings.Join(lines, "\n\n")
}

func formatDesktopTaskRunning(items []DesktopTaskStatus, lang string) string {
	hant, en := desktopTaskLang(lang)
	labels := make([]string, 0, len(items))
	for _, item := range items {
		labels = append(labels, desktopTaskStatusLabel(item, lang))
	}
	if len(labels) == 1 {
		line := "在做。这件是「" + labels[0] + "」。"
		if en {
			line = `Working on "` + labels[0] + `".`
		} else if hant {
			line = "在做。這件是「" + labels[0] + "」。"
		}
		if extra := desktopTaskProgressLine(items[0]); extra != "" {
			return line + "\n" + extra
		}
		return line
	}
	head := "在做这几件："
	if en {
		head = "Working on these:"
	} else if hant {
		head = "在做這幾件："
	}
	lines := make([]string, 0, len(labels)+1)
	lines = append(lines, head)
	lines = append(lines, labels...)
	return strings.Join(lines, "\n")
}

func desktopTaskStatusLine(item DesktopTaskStatus, lang string, withResult, showTitle bool) string {
	label := desktopTaskStatusLabel(item, lang)
	hant, en := desktopTaskLang(lang)
	var line string
	switch item.Status {
	case "running":
		return formatDesktopTaskRunning([]DesktopTaskStatus{item}, lang)
	case "queued":
		if en {
			line = "Queued and waiting to start."
		} else if hant {
			line = "排隊等待開始。"
		} else {
			line = "排队等待开始。"
		}
	case "waiting":
		if en {
			line = "Waiting for your reply."
		} else if hant {
			line = "正在等你的回覆。"
		} else {
			line = "正在等你的回复。"
		}
	case "paused":
		if en {
			line = "Paused — let me know when you want to resume."
		} else if hant {
			line = "已暫停，等你說繼續。"
		} else {
			line = "已暂停，等你说继续。"
		}
	case "failed", "cancelled":
		if en {
			line = "That one did not finish."
		} else if hant {
			line = "沒有完成。"
		} else {
			line = "没有完成。"
		}
	default:
		if not := desktopOutcomeStatusLine(item.TaskOutcome, hant, en); not != "" {
			line = not
			break
		}
		if en {
			line = "That one is done."
		} else if hant {
			line = "已經做完。"
		} else {
			line = "已经做完。"
		}
	}
	if showTitle && label != "" {
		if en {
			line = `"` + label + `". ` + line
		} else if hant {
			line = line + "這件是「" + label + "」。"
		} else {
			line = line + "这件是「" + label + "」。"
		}
	}
	if !withResult || item.Status == "running" {
		return line
	}
	if item.Status == "waiting" || item.Status == "paused" || item.Status == "queued" {
		if extra := desktopTaskProgressLine(item); extra != "" {
			return line + "\n" + extra
		}
		return line
	}
	detail := desktopTaskBody(item.Text)
	if detail == "" || desktopbot.Filler(detail) {
		detail = desktopTaskBody(item.Error)
	}
	if desktopbot.Filler(detail) {
		detail = ""
	}
	detail = clipDesktopRunes(detail, desktopTaskStatusKeep)
	if detail == "" || detail == label {
		if extra := desktopTaskProgressLine(item); extra != "" {
			return line + "\n" + extra
		}
		return line
	}
	if extra := desktopTaskProgressLine(item); extra != "" {
		return line + "\n" + detail + "\n" + extra
	}
	return line + "\n" + detail
}

func desktopTaskProgressLine(item DesktopTaskStatus) string {
	if strings.TrimSpace(item.WhereWeAre) == "" && strings.TrimSpace(item.NextStep) == "" && strings.TrimSpace(item.OpenProblems) == "" {
		return ""
	}
	return desktopbot.ReadProgress("", desktopbot.Sections{
		WhereWeAre:   item.WhereWeAre,
		NextStep:     item.NextStep,
		OpenProblems: item.OpenProblems,
	}, false).Text
}
