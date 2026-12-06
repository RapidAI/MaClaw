package guiapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// desktopBotReportSink records a scheduled result. Production leaves it nil.
var desktopBotReportSink func(payload string)

// ArmDesktopBotSchedule creates or cancels timed work for one bot.
// intervalMinutes above zero repeats. Otherwise hour and minute are the clock.
// dayOfWeek is -1 for every day, or 0 through 6. mode is create or cancel.
// An empty name on cancel stops every timed job of this bot.
// The return is the task id, or the number of jobs cancelled.
func (a *App) ArmDesktopBotSchedule(botID, name, mode, action string, intervalMinutes, hour, minute, dayOfWeek int) (string, error) {
	if a == nil {
		return "", fmt.Errorf("scheduler unavailable")
	}
	owner, id, err := desktopBotIdentity(a.desktopBotAccountUserID(), botID)
	if err != nil {
		return "", err
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "create"
	}
	name = clipRunes(strings.TrimSpace(name), 80)
	action = strings.TrimSpace(action)
	mgr := a.scheduledTaskManagerForIMHandler()
	if mgr == nil {
		return "", fmt.Errorf("scheduler unavailable")
	}
	if mode == "cancel" {
		n := cancelDesktopBotSchedules(mgr, owner, id, name)
		if n == 0 {
			return "", fmt.Errorf("no desktop bot schedule matched")
		}
		log.Printf("[desktop-bot-schedule] cancel owner=%q bot=%q name_len=%d n=%d", owner, id, len([]rune(name)), n)
		a.noteDesktopBotSchedulesChanged()
		return strconv.Itoa(n), nil
	}
	if mode != "create" {
		return "", fmt.Errorf("desktop bot understanding omitted the schedule")
	}
	if dayOfWeek < -1 || dayOfWeek > 6 {
		return "", fmt.Errorf("desktop bot understanding omitted the schedule")
	}
	task := scheduler.ScheduledTask{
		Name:            name,
		Action:          action,
		DesktopBotID:    id,
		DesktopBotOwner: owner,
		TaskType:        scheduler.TaskTypeProcess,
		DayOfWeek:       dayOfWeek,
		IntervalMinutes: intervalMinutes,
		Hour:            hour,
		Minute:          minute,
	}
	if intervalMinutes > 0 {
		if intervalMinutes > 7*24*60 {
			return "", fmt.Errorf("desktop bot understanding omitted the schedule")
		}
		task.Hour = 0
		task.Minute = 0
	} else if hour < 0 || hour > 23 || minute < 0 || minute > 59 {
		return "", fmt.Errorf("desktop bot understanding omitted the schedule")
	}
	var mine []scheduler.ScheduledTask
	for _, existing := range mgr.List() {
		if existing.Status != "active" || existing.DesktopBotID != id || existing.DesktopBotOwner != owner {
			continue
		}
		mine = append(mine, existing)
	}
	rowID, keptAction := "", ""
	for _, existing := range mine {
		if name != "" && existing.Name == name {
			rowID, keptAction = existing.ID, strings.TrimSpace(existing.Action)
			break
		}
	}
	if rowID == "" && action != "" {
		for _, existing := range mine {
			if strings.TrimSpace(existing.Action) == action {
				rowID, keptAction = existing.ID, strings.TrimSpace(existing.Action)
				break
			}
		}
	}
	if rowID != "" {
		if action == "" {
			action = keptAction
		}
		if err := mgr.Update(rowID, map[string]interface{}{
			"name":             name,
			"action":           action,
			"hour":             task.Hour,
			"minute":           task.Minute,
			"day_of_week":      task.DayOfWeek,
			"interval_minutes": task.IntervalMinutes,
		}); err != nil {
			return "", err
		}
		log.Printf("[desktop-bot-schedule] update id=%s bot=%q interval=%d hour=%d minute=%d", rowID, id, task.IntervalMinutes, task.Hour, task.Minute)
		a.noteDesktopBotSchedulesChanged()
		return rowID, nil
	}
	if action == "" {
		return "", fmt.Errorf("desktop bot understanding omitted the work order")
	}
	if task.Name == "" {
		task.Name = clipRunes(action, 40)
	}
	taskID, err := mgr.Add(task)
	if err != nil {
		return "", err
	}
	log.Printf("[desktop-bot-schedule] create id=%s bot=%q interval=%d hour=%d minute=%d", taskID, id, task.IntervalMinutes, task.Hour, task.Minute)
	a.noteDesktopBotSchedulesChanged()
	return taskID, nil
}

func (a *App) noteDesktopBotSchedulesChanged() {
	if a == nil {
		return
	}
	a.emitEvent("scheduled-tasks-changed")
}

// desktopBotScheduleWeekday is the weekday already stored for this timer.
// A schedule decision that omits day_of_week means that weekday stays.
func (a *App) desktopBotScheduleWeekday(botID, name string) (int, bool) {
	name = strings.TrimSpace(name)
	if a == nil || name == "" {
		return 0, false
	}
	listed, err := a.ListDesktopBotSchedules(botID)
	if err != nil {
		return 0, false
	}
	for _, item := range listed {
		if item.Name == name {
			return item.DayOfWeek, true
		}
	}
	return 0, false
}

// DesktopBotScheduleInfo is one timed job of this bot, for the schedules tab.
type DesktopBotScheduleInfo struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Action          string `json:"action"`
	IntervalMinutes int    `json:"interval_minutes"`
	Hour            int    `json:"hour"`
	Minute          int    `json:"minute"`
	DayOfWeek       int    `json:"day_of_week"`
	NextRunAt       string `json:"next_run_at,omitempty"`
	Status          string `json:"status,omitempty"`
}

// errDesktopSchedulesLocal means this process has no hub to ask, so the
// display copy on this computer is the only list. Any other error is shown.
// Falling back to an empty local copy is what painted "还没有定时任务" while
// the host clock was running.
var errDesktopSchedulesLocal = errors.New("hub schedules are not configured")

func desktopBotSchedulesUseLocal(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errDesktopSchedulesLocal) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "Hub URL not configured") || strings.Contains(msg, "Hub token not configured")
}

// ListDesktopBotSchedules returns this bot's timed jobs. The host clock is
// the list every desktop and the phone share. A machine with no hub falls
// back to the copy this computer armed for display.
func (a *App) ListDesktopBotSchedules(botID string) ([]DesktopBotScheduleInfo, error) {
	if a == nil {
		return nil, fmt.Errorf("scheduler unavailable")
	}
	remote, err := a.listDesktopBotSchedulesFromHub(botID)
	if err == nil {
		return remote, nil
	}
	if desktopBotSchedulesUseLocal(err) {
		return a.listLocalDesktopBotSchedules(botID)
	}
	return nil, err
}

func (a *App) listDesktopBotSchedulesFromHub(botID string) ([]DesktopBotScheduleInfo, error) {
	if testing.Testing() && desktopBotExchangeOverride == nil {
		return nil, errDesktopSchedulesLocal
	}
	if desktopBotExchangeOverride == nil {
		if _, _, err := a.getHubCredentials(); err != nil {
			return nil, err
		}
	}
	_, id, err := desktopBotIdentity(a.desktopBotAccountUserID(), botID)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []DesktopBotScheduleInfo `json:"items"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	path := "/api/v1/bots/" + url.PathEscape(id) + "/schedules"
	if err := a.desktopBotCall(ctx, "GET", path, nil, &out, 8*time.Second); err != nil {
		return nil, err
	}
	if out.Items == nil {
		out.Items = []DesktopBotScheduleInfo{}
	}
	return out.Items, nil
}

func (a *App) listLocalDesktopBotSchedules(botID string) ([]DesktopBotScheduleInfo, error) {
	owner, id, err := desktopBotIdentity(a.desktopBotAccountUserID(), botID)
	if err != nil {
		return nil, err
	}
	mgr := a.scheduledTaskManagerForIMHandler()
	if mgr == nil {
		return []DesktopBotScheduleInfo{}, nil
	}
	out := make([]DesktopBotScheduleInfo, 0)
	for _, task := range mgr.List() {
		if task.DesktopBotID != id || task.DesktopBotOwner != owner {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(task.Name), "watch-job:") {
			continue
		}
		info := DesktopBotScheduleInfo{
			ID:              task.ID,
			Name:            task.Name,
			Action:          task.Action,
			IntervalMinutes: task.IntervalMinutes,
			Hour:            task.Hour,
			Minute:          task.Minute,
			DayOfWeek:       task.DayOfWeek,
			Status:          task.Status,
		}
		if task.NextRunAt != nil && !task.NextRunAt.IsZero() {
			info.NextRunAt = task.NextRunAt.Local().Format(time.RFC3339)
		}
		out = append(out, info)
	}
	return out, nil
}

// DeleteDesktopBotSchedule removes one timed job of this bot from the host
// clock, and from the local display copy when that copy still has the row.
func (a *App) DeleteDesktopBotSchedule(botID, taskID string) error {
	if a == nil {
		return fmt.Errorf("scheduler unavailable")
	}
	owner, id, err := desktopBotIdentity(a.desktopBotAccountUserID(), botID)
	if err != nil {
		return err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return fmt.Errorf("no desktop bot schedule matched")
	}
	hubErr := a.deleteDesktopBotScheduleOnHub(id, taskID)
	if hubErr == nil {
		_ = a.deleteLocalDesktopBotSchedule(owner, id, taskID)
		log.Printf("[desktop-bot-schedule] delete id=%s bot=%q", taskID, id)
		a.noteDesktopBotSchedulesChanged()
		return nil
	}
	// The host clock is the one that fires. A local row disappearing while
	// that clock refused the delete would look like the timer had stopped.
	if !desktopBotSchedulesUseLocal(hubErr) {
		return hubErr
	}
	if err := a.deleteLocalDesktopBotSchedule(owner, id, taskID); err != nil {
		return err
	}
	log.Printf("[desktop-bot-schedule] delete id=%s bot=%q", taskID, id)
	a.noteDesktopBotSchedulesChanged()
	return nil
}

func (a *App) deleteDesktopBotScheduleOnHub(botID, taskID string) error {
	if testing.Testing() && desktopBotExchangeOverride == nil {
		return errDesktopSchedulesLocal
	}
	if desktopBotExchangeOverride == nil {
		if _, _, err := a.getHubCredentials(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	path := "/api/v1/bots/" + url.PathEscape(botID) + "/schedules/" + url.PathEscape(taskID)
	return a.desktopBotCall(ctx, "DELETE", path, nil, nil, 8*time.Second)
}

func (a *App) deleteLocalDesktopBotSchedule(owner, id, taskID string) error {
	mgr := a.scheduledTaskManagerForIMHandler()
	if mgr == nil {
		return fmt.Errorf("scheduler unavailable")
	}
	matched := false
	for _, task := range mgr.List() {
		if task.ID != taskID {
			continue
		}
		if task.DesktopBotID != id || task.DesktopBotOwner != owner {
			return fmt.Errorf("no desktop bot schedule matched")
		}
		matched = true
		break
	}
	if !matched {
		return fmt.Errorf("no desktop bot schedule matched")
	}
	err := mgr.Delete(taskID)
	if err != nil && strings.Contains(err.Error(), "cancellation requested") {
		err = mgr.ForceDelete(taskID)
	}
	return err
}

// PauseDesktopBotSchedule holds one timer of this bot.
//
// The clock that matters is the host's. The schedule's commitment is the
// control-plane identity of the series, and MaClawSrv's mirror stops the
// next occurrence when that commitment is paused. A row this computer still
// owns (a leftover of a machine with no hub) is paused here.
func (a *App) PauseDesktopBotSchedule(botID, taskID string) error {
	return a.setDesktopBotSchedulePaused(botID, taskID, true)
}

// ResumeDesktopBotSchedule releases a paused timer. It does not create a
// replacement occurrence: the next one happens on the stored clock.
func (a *App) ResumeDesktopBotSchedule(botID, taskID string) error {
	return a.setDesktopBotSchedulePaused(botID, taskID, false)
}

func (a *App) setDesktopBotSchedulePaused(botID, taskID string, paused bool) error {
	if a == nil {
		return fmt.Errorf("scheduler unavailable")
	}
	owner, id, err := desktopBotIdentity(a.desktopBotAccountUserID(), botID)
	if err != nil {
		return err
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return fmt.Errorf("no desktop bot schedule matched")
	}
	action := "resume"
	if paused {
		action = "pause"
	}
	// The host clock owns the row, so the command travels to the commitment
	// instead of this computer's copy of it.
	if a.desktopBotHubReachable() {
		commitmentID := agentservice.ScheduleCommitmentID(taskID)
		if commitmentID != "" {
			if err := a.postDesktopBotCommitmentCommand(id, commitmentID, action, map[string]string{}); err != nil {
				return err
			}
			log.Printf("[desktop-bot-schedule] %s id=%s bot=%q via commitment", action, taskID, id)
			a.noteDesktopBotSchedulesChanged()
			return nil
		}
	}
	// No hub to ask: this computer still holds the clock row.
	return a.setLocalDesktopBotSchedulePaused(owner, id, taskID, paused)
}

// desktopBotHubReachable reports whether this process can talk to a hub at
// all. The list path uses the same rule: a machine without a hub shows its
// own clock rows.
func (a *App) desktopBotHubReachable() bool {
	if desktopBotExchangeOverride != nil {
		return true
	}
	if testing.Testing() {
		return false
	}
	if _, _, err := a.getHubCredentials(); err != nil {
		return false
	}
	return true
}

func (a *App) setLocalDesktopBotSchedulePaused(owner, id, taskID string, paused bool) error {
	mgr := a.scheduledTaskManagerForIMHandler()
	if mgr == nil {
		return fmt.Errorf("scheduler unavailable")
	}
	matched := false
	for _, task := range mgr.List() {
		if task.ID != taskID {
			continue
		}
		if task.DesktopBotID != id || task.DesktopBotOwner != owner {
			return fmt.Errorf("no desktop bot schedule matched")
		}
		matched = true
		break
	}
	if !matched {
		return fmt.Errorf("no desktop bot schedule matched")
	}
	// A running occurrence owns the turn it started, and pausing the clock
	// row would cancel that turn. The person is asked to wait for it.
	if mgr.Running(taskID) {
		return fmt.Errorf("the timer is running; pause it after this turn finishes")
	}
	var err error
	if paused {
		err = mgr.Pause(taskID)
	} else {
		err = mgr.Resume(taskID)
	}
	if err != nil {
		return err
	}
	log.Printf("[desktop-bot-schedule] paused=%v id=%s bot=%q local", paused, taskID, id)
	a.noteDesktopBotSchedulesChanged()
	return nil
}

// desktopBotBusySink records schedule runs on that bot's own desktop.
// Tests read it; production also emits desktop-bot-busy for the Bot page.
var desktopBotBusySink func(botID string, busy bool)

// desktopBotBusyCount is how many schedule occurrences of one owner and bot
// are inside relay right now. The Bot page reads it on open, because the
// busy event fired while that page was closed.
var (
	desktopBotBusyMu    sync.Mutex
	desktopBotBusySeq   int64
	desktopBotBusyCount = map[string]int{}
)

func desktopBotBusyKey(owner, botID string) string {
	return owner + "\x00" + botID
}

func noteDesktopBotBusyCount(owner, botID string, busy bool) (int64, int) {
	desktopBotBusyMu.Lock()
	defer desktopBotBusyMu.Unlock()
	desktopBotBusySeq++
	key := desktopBotBusyKey(owner, botID)
	count := desktopBotBusyCount[key]
	if busy {
		count++
	} else if count > 0 {
		count--
	}
	if count <= 0 {
		delete(desktopBotBusyCount, key)
		count = 0
	} else {
		desktopBotBusyCount[key] = count
	}
	return desktopBotBusySeq, count
}

// DesktopBotBusyMark is one bot whose schedule still holds its own desktop.
type DesktopBotBusyMark struct {
	OwnerID string `json:"owner_id"`
	BotID   string `json:"bot_id"`
	Count   int    `json:"count"`
}

// DesktopBotBusySnapshot is the schedule holds for one account.
// Seq moves forward on every hold change. A page that already applied a
// newer event ignores an older snapshot. Runs are chat turns still on the
// keyboard, including ones whose bubble has aged off the pending list.
type DesktopBotBusySnapshot struct {
	Seq   int64                `json:"seq"`
	Marks []DesktopBotBusyMark `json:"marks"`
	Runs  []string             `json:"runs"`
	// RunCounts is how many of each bot's runs are on the keyboard: one bot
	// may run several jobs at once, so the page tracks a set, not one run.
	RunCounts map[string]int `json:"run_counts"`
}

// GetDesktopBotBusy lists schedule holds for owner. An empty owner lists every
// account, which is what a signed-out page uses to keep the keyboard closed.
func (a *App) GetDesktopBotBusy(owner string) DesktopBotBusySnapshot {
	owner = strings.TrimSpace(owner)
	desktopBotBusyMu.Lock()
	out := DesktopBotBusySnapshot{Seq: desktopBotBusySeq, Marks: []DesktopBotBusyMark{}}
	for key, count := range desktopBotBusyCount {
		if count <= 0 {
			continue
		}
		markOwner, botID, ok := strings.Cut(key, "\x00")
		if !ok || botID == "" || (owner != "" && markOwner != owner) {
			continue
		}
		out.Marks = append(out.Marks, DesktopBotBusyMark{OwnerID: markOwner, BotID: botID, Count: count})
	}
	sort.Slice(out.Marks, func(i, j int) bool {
		if out.Marks[i].BotID == out.Marks[j].BotID {
			return out.Marks[i].OwnerID < out.Marks[j].OwnerID
		}
		return out.Marks[i].BotID < out.Marks[j].BotID
	})
	desktopBotBusyMu.Unlock()
	out.Runs = desktopDrivingRuns(owner)
	out.RunCounts = desktopDrivingRunCounts(owner)
	return out
}

// desktopDrivingRunCounts counts each bot's turns still on the keyboard, with
// the same owner rule as desktopDrivingRuns.
func desktopDrivingRunCounts(owner string) map[string]int {
	owner = strings.TrimSpace(owner)
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	out := map[string]int{}
	for _, run := range activeDesktopRuns {
		if run == nil || run.WaitingForUser {
			continue
		}
		botID := strings.TrimSpace(run.BotID)
		if botID == "" {
			continue
		}
		runOwner := desktopRunOwner(run.SessionKey)
		if owner != "" && runOwner != "" && runOwner != owner {
			continue
		}
		out[botID]++
	}
	return out
}

func desktopRunOwner(sessionKey string) string {
	sessionKey = strings.TrimSpace(sessionKey)
	split := strings.LastIndex(sessionKey, ":")
	if split <= 0 {
		return ""
	}
	return strings.TrimSpace(sessionKey[:split])
}

// desktopDrivingRuns lists bots whose cloud-desktop turn is still on the
// keyboard. A turn that stopped to ask the person is not driving. An empty
// owner keeps a turn whose session did not name an account, so that keyboard
// stays closed for whoever has the page open.
func desktopDrivingRuns(owner string) []string {
	owner = strings.TrimSpace(owner)
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	seen := map[string]struct{}{}
	for _, run := range activeDesktopRuns {
		if run == nil || run.WaitingForUser {
			continue
		}
		botID := strings.TrimSpace(run.BotID)
		if botID == "" {
			continue
		}
		runOwner := desktopRunOwner(run.SessionKey)
		if owner != "" && runOwner != "" && runOwner != owner {
			continue
		}
		seen[botID] = struct{}{}
	}
	out := make([]string, 0, len(seen))
	for botID := range seen {
		out = append(out, botID)
	}
	sort.Strings(out)
	return out
}

func desktopRunDriving(botID string) (bool, string) {
	count, owner := desktopRunDrivingCount(botID)
	return count > 0, owner
}

// desktopRunDrivingCount is how many of this bot's runs are on the keyboard.
func desktopRunDrivingCount(botID string) (int, string) {
	botID = strings.TrimSpace(botID)
	activeDesktopRunsMu.Lock()
	defer activeDesktopRunsMu.Unlock()
	owner := ""
	count := 0
	prefix := botID + desktopRunSeparator
	for key, run := range activeDesktopRuns {
		if run == nil || !strings.HasPrefix(key, prefix) || run.WaitingForUser {
			continue
		}
		count++
		if owner == "" {
			owner = desktopRunOwner(run.SessionKey)
		}
	}
	return count, owner
}

// publishDesktopRunDriving tells the Bot page whether this bot's turn still
// has the shared keyboard. The page may have dropped the chat bubble.
func (a *App) publishDesktopRunDriving(botID string) {
	botID = strings.TrimSpace(botID)
	if a == nil || botID == "" {
		return
	}
	count, owner := desktopRunDrivingCount(botID)
	raw, err := json.Marshal(map[string]any{
		"bot_id":      botID,
		"owner_id":    owner,
		"run_driving": count > 0,
		"run_count":   count,
	})
	if err != nil {
		return
	}
	a.emitEvent("desktop-bot-busy", string(raw))
}

func (a *App) noteDesktopBotBusy(botID, owner string, busy bool) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return
	}
	owner = strings.TrimSpace(owner)
	seq, count := noteDesktopBotBusyCount(owner, botID, busy)
	if desktopBotBusySink != nil {
		desktopBotBusySink(botID, busy)
	}
	if a == nil {
		return
	}
	raw, err := json.Marshal(map[string]any{
		"bot_id":   botID,
		"owner_id": owner,
		"busy":     busy,
		"count":    count,
		"seq":      seq,
	})
	if err != nil {
		return
	}
	a.emitEvent("desktop-bot-busy", string(raw))
}

// dropLocalDesktopBotScheduleRows removes bot timers from this computer's
// schedule. A watch-job stays, including a paused historical patrol. The
// server clock is the one that fires a bot timer.
func dropLocalDesktopBotScheduleRows(mgr *scheduler.Manager) int {
	if mgr == nil {
		return 0
	}
	var ids []string
	for _, task := range mgr.List() {
		if strings.TrimSpace(task.DesktopBotID) == "" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(task.Name), "watch-job:") {
			continue
		}
		ids = append(ids, task.ID)
	}
	n := 0
	for _, id := range ids {
		err := mgr.Delete(id)
		if err == nil || strings.Contains(err.Error(), "cancellation requested") {
			n++
		}
	}
	return n
}

func cancelDesktopBotSchedules(mgr *scheduler.Manager, owner, botID, name string) int {
	if mgr == nil {
		return 0
	}
	var ids []string
	for _, task := range mgr.List() {
		if task.DesktopBotID != botID || task.DesktopBotOwner != owner {
			continue
		}
		if name != "" && task.Name != name {
			continue
		}
		ids = append(ids, task.ID)
	}
	n := 0
	for _, id := range ids {
		err := mgr.Delete(id)
		if err == nil || strings.Contains(err.Error(), "cancellation requested") {
			n++
		}
	}
	return n
}

// executeDesktopBotScheduledTask does not start the round. MaClawSrv Intake
// writes the row onto the host clock and that clock calls SendMessage.
// A local fire would be a second run of the same timer. Closing this
// process does not skip 08:00.
func (a *App) executeDesktopBotScheduledTask(ctx context.Context, task *scheduler.ScheduledTask) (string, error) {
	if task == nil || strings.TrimSpace(task.DesktopBotID) == "" {
		return "", fmt.Errorf("desktop bot id is required")
	}
	return "", nil
}

func desktopScheduleReports(text string, result desktopBotRelayResult, runErr error) bool {
	failure := ""
	if runErr != nil {
		failure = runErr.Error()
	}
	decision := desktopbot.Speak(desktopbot.SpeakInput{
		Origin:      "schedule",
		Channel:     "desktop",
		SendToUser:  result.SendToUser,
		Prose:       text,
		Failed:      runErr != nil,
		FailureText: failure,
		Ask:         strings.TrimSpace(result.AskUserQuestion) != "" || strings.TrimSpace(result.AskUserSecretName) != "",
		AskText:     result.AskUserQuestion,
		Handoff:     result.UserControl || strings.TrimSpace(result.AttentionReason) != "",
		Changed:     strings.TrimSpace(result.SendToUser) != "" && !desktopbot.NotContent(result.SendToUser),
		Done:        strings.TrimSpace(result.SendToUser) != "" && !desktopbot.NotContent(result.SendToUser) && desktopTaskOutcomeOf(result.TaskOutcome) == "done",
	})
	// A scheduled run whose task is not done is reported, never left quiet.
	return decision.Report || result.UserControl || strings.TrimSpace(result.AttentionReason) != "" || desktopTaskOutcomeNeedsReport(result.TaskOutcome)
}

func (a *App) reportDesktopBotSchedule(task *scheduler.ScheduledTask, text string, result desktopBotRelayResult, runErr error) {
	if a == nil || task == nil {
		return
	}
	botID := strings.TrimSpace(task.DesktopBotID)
	owner := strings.TrimSpace(task.DesktopBotOwner)
	if owner == "" {
		owner = "local"
	}
	requestID := fmt.Sprintf("desktop-bot-sched-%s-%d", strings.TrimSpace(task.ID), time.Now().UnixNano())
	shots, local, ids := landDesktopBotMedia(botID, result.Images, result.Files)
	visible := desktopbot.Visible(desktopbot.Turn{Prose: text, SendToUser: result.SendToUser})
	payload := map[string]any{
		"request_id":      requestID,
		"session_key":     desktopBotLocalSessionKey(owner, botID),
		"bot_id":          botID,
		"owner_id":        owner,
		"schedule_report": true,
	}
	if text != "" && !desktopbot.NotContent(text) {
		payload["text"] = text
	}
	if visible.Bubble && !visible.Failed {
		payload["send_to_user"] = localizeDesktopPaths(visible.Sentence, append(append([]string{}, shots...), local...))
	}
	if len(shots) > 0 {
		payload["desktop_shot_paths"] = shots
	}
	if len(local) > 0 {
		payload["local_file_paths"] = local
	}
	if runErr != nil {
		payload["error"] = runErr.Error()
	}
	if len(ids) > 0 {
		payload["desktop_attachment_ids"] = ids
	}
	if result.UserControl || strings.TrimSpace(result.AttentionReason) != "" {
		payload["desktop_handoff_url"] = result.NovncURL
		payload["desktop_user_control"] = result.UserControl
		payload["attention_reason"] = strings.TrimSpace(result.AttentionReason)
	}
	if o := desktopTaskOutcomeOf(result.TaskOutcome); o != "" {
		payload["task_outcome"] = o
	}
	if question := strings.TrimSpace(result.AskUserQuestion); question != "" || strings.TrimSpace(result.AskUserSecretName) != "" {
		payload["ask_user_input_type"] = strings.TrimSpace(result.AskUserInputType)
		payload["ask_user_secret_name"] = strings.TrimSpace(result.AskUserSecretName)
		payload["ask_user_question"] = question
		payload["ask_user_options_json"] = strings.TrimSpace(result.AskUserOptionsJSON)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if desktopBotReportSink != nil {
		desktopBotReportSink(string(raw))
	}
	a.emitEvent("desktop-bot-report", string(raw))
}
