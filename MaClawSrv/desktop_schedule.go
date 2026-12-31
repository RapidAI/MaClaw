package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

// runDesktopBotSchedule starts the bot turn for one due desktop-bot row.
// Tests replace it. Production calls SendMessage on that bot's instance.
var runDesktopBotSchedule = runDesktopBotScheduledTask

// desktopScheduleService is the commitment control plane used to project a
// recurring timer as one durable responsibility. Tests that exercise only the
// scheduler leave it nil; production binds it in initScheduler.
var desktopScheduleService *agentservice.Service

func scheduleCommitmentInputForTask(task scheduler.ScheduledTask) agentservice.ScheduleCommitmentProjectionInput {
	tenant := strings.TrimSpace(task.OwnerTenantID)
	if tenant == "" {
		tenant = "system"
	}
	owner := strings.TrimSpace(task.OwnerUserID)
	if owner == "" {
		owner = strings.TrimSpace(task.DesktopBotOwner)
	}
	return agentservice.ScheduleCommitmentProjectionInput{
		TaskID:     task.ID,
		TenantID:   tenant,
		UserID:     owner,
		BotID:      strings.TrimSpace(task.DesktopBotID),
		Title:      strings.TrimSpace(task.Name),
		Request:    strings.TrimSpace(task.Action),
		NextAction: "waiting for timer " + strings.TrimSpace(task.Name),
		NextWakeAt: func() time.Time {
			if task.NextRunAt != nil {
				return task.NextRunAt.UTC()
			}
			return time.Time{}
		}(),
		Paused: task.Status == "paused",
	}
}

func syncDesktopScheduleCommitmentTask(svc *agentservice.Service, task scheduler.ScheduledTask) {
	if svc == nil || strings.TrimSpace(task.ID) == "" || strings.TrimSpace(task.DesktopBotID) == "" {
		return
	}
	if strings.HasPrefix(strings.TrimSpace(task.Name), desktopLongJobTaskPrefix) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := svc.EnsureScheduleCommitment(ctx, scheduleCommitmentInputForTask(task)); err != nil {
		log.Printf("[desktop-schedule] commitment projection task=%s failed: %v", task.ID, err)
	}
	// Every projection sync doubles as the wakeup clock's planning point:
	// arm, edit, resume, startup reconcile and fire bookkeeping all reach
	// this function, and the insert itself is idempotent per occurrence.
	ensureDesktopScheduleWakeup(svc, task)
}

func syncDesktopScheduleCommitments(svc *agentservice.Service, mgr *scheduler.Manager) {
	if svc == nil || mgr == nil {
		return
	}
	for _, task := range mgr.List() {
		syncDesktopScheduleCommitmentTask(svc, task)
		if strings.TrimSpace(task.DesktopBotID) == "" || strings.HasPrefix(strings.TrimSpace(task.Name), desktopLongJobTaskPrefix) {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c, err := svc.GetCommitment(ctx, agentservice.ScheduleCommitmentID(task.ID))
		cancel()
		if err != nil {
			continue
		}
		// Cancellation of the commitment is authoritative. If the best-effort
		// control mirror failed, the next projection reconcile removes the clock row
		// instead of resurrecting a duty the user explicitly closed.
		if c.Status == agentservice.CommitmentStatusClosed {
			if err := mgr.ForceDelete(task.ID); err != nil && !strings.Contains(err.Error(), "not found") {
				log.Printf("[desktop-schedule] remove closed commitment timer task=%s failed: %v", task.ID, err)
			}
			continue
		}
		// A paused active occurrence is still owned by its scheduler running lease,
		// so pausing the row there would cancel the very run the user asked to hold.
		// Once no occurrence is running, the clock row itself must not fire.
		if c.Status == agentservice.CommitmentStatusWaiting && c.WaitReason == agentservice.CommitmentWaitUserPause && task.Status == "active" && !mgr.Running(task.ID) {
			if err := mgr.Pause(task.ID); err != nil && !strings.Contains(err.Error(), "not found") {
				log.Printf("[desktop-schedule] pause timer task=%s failed: %v", task.ID, err)
			}
		}
		if c.Status == agentservice.CommitmentStatusWaiting && c.WaitReason == agentservice.CommitmentWaitUserInput && task.Status == "active" && !mgr.Running(task.ID) {
			healCtx, healCancel := context.WithTimeout(context.Background(), 2*time.Second)
			svc.HealStaleScheduleCommitmentWait(healCtx, c.ID)
			healCancel()
		}
	}
}

func closeDesktopScheduleCommitments(taskIDs []string) {
	svc := desktopScheduleService
	if svc == nil {
		return
	}
	for _, id := range taskIDs {
		commitmentID := agentservice.ScheduleCommitmentID(id)
		if commitmentID == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := svc.CloseScheduleCommitment(ctx, commitmentID, "schedule cancelled"); err != nil {
			log.Printf("[desktop-schedule] close commitment=%s failed: %v", commitmentID, err)
		}
		cancel()
	}
}

func desktopScheduleCommitmentControl(mgr *scheduler.Manager) func(context.Context, agentservice.Commitment, string) error {
	return func(ctx context.Context, c agentservice.Commitment, action string) error {
		if mgr == nil {
			return nil
		}
		taskID := agentservice.ScheduleTaskIDFromCommitmentID(c.ID)
		if taskID == "" {
			return nil
		}
		notFound := func(err error) bool { return err != nil && strings.Contains(err.Error(), "not found") }
		switch action {
		case "pause":
			// While an occurrence is running, its running-task lease already blocks
			// the next firing. Pausing the manager row would cancel that held turn.
			if mgr.Running(taskID) {
				return nil
			}
			if err := mgr.Pause(taskID); err != nil && !notFound(err) {
				return err
			}
		case "resume":
			if err := mgr.Resume(taskID); err != nil && !notFound(err) {
				return err
			}
			if task := mgr.Get(taskID); task != nil {
				syncDesktopScheduleCommitmentTask(desktopScheduleService, *task)
			}
		case "cancel":
			if err := mgr.ForceDelete(taskID); err != nil && !notFound(err) {
				return err
			}
		}
		return nil
	}
}

// persistDesktopBotSchedule writes the Intake decision onto the host clock.
// The desktop does not copy that row into its own scheduled-task list.
func persistDesktopBotSchedule(p agentservice.Principal, instanceID string, in agentservice.BotIntakeInput, decision agentservice.BotIntake) error {
	if decision.Kind != "schedule" || decision.Schedule == nil {
		return nil
	}
	if err := armDesktopBotSchedule(getSrvSchedulerManager(), p, instanceID, in.BotID, in.Content, decision); err != nil {
		log.Printf("[desktop-schedule] bot=%s instance=%s: %v", strings.TrimSpace(in.BotID), strings.TrimSpace(instanceID), err)
		return err
	}
	return nil
}

// armDesktopBotSchedule creates, updates, or cancels one bot's timer.
// The name is the timer. A later decision that uses that name replaces the
// stored order with the decision's instruction and writes the clock the
// decision carries. The same stored order updates that row's clock.
// A different name is a new timer.
func armDesktopBotSchedule(mgr *scheduler.Manager, p agentservice.Principal, instanceID, botID, content string, decision agentservice.BotIntake) error {
	if mgr == nil {
		return fmt.Errorf("desktop bot clock is not running")
	}
	if decision.Schedule == nil {
		return fmt.Errorf("desktop bot schedule is missing")
	}
	botID = strings.TrimSpace(botID)
	instanceID = strings.TrimSpace(instanceID)
	if botID == "" || instanceID == "" {
		return fmt.Errorf("desktop bot schedule needs a bot and an instance")
	}
	mode := strings.ToLower(strings.TrimSpace(decision.Schedule.Mode))
	if mode == "" {
		mode = "create"
	}
	if mode == "cancel" {
		n, runningLeft := cancelDesktopBotSchedules(mgr, instanceID, botID, decision.Schedule.Name)
		log.Printf("[desktop-schedule] cancel bot=%s instance=%s n=%d running=%d", botID, instanceID, n, runningLeft)
		return nil
	}
	if mode != "create" {
		return fmt.Errorf("desktop bot schedule mode %q is unknown", mode)
	}
	givenName := strings.TrimSpace(decision.Schedule.Name)
	action := strings.TrimSpace(decision.Instruction)
	hour, minute, day := 0, 0, -1
	interval := decision.Schedule.IntervalMinutes
	if interval > 0 {
		hour, minute = 0, 0
		if decision.Schedule.Hour != nil && decision.Schedule.Minute != nil {
			hour = *decision.Schedule.Hour
			minute = *decision.Schedule.Minute
		}
	} else {
		if decision.Schedule.Hour != nil {
			hour = *decision.Schedule.Hour
		}
		if decision.Schedule.Minute != nil {
			minute = *decision.Schedule.Minute
		}
	}
	if decision.Schedule.DayOfWeek != nil {
		day = *decision.Schedule.DayOfWeek
	}
	claimUntaggedTimerByName(mgr, instanceID, botID, strings.TrimSpace(p.UserID), givenName)
	var mine []scheduler.ScheduledTask
	for _, existing := range mgr.List() {
		if existing.Status != "active" || existing.InstanceID != instanceID || existing.DesktopBotID != botID {
			continue
		}
		mine = append(mine, existing)
	}
	matchedID, matchedName, matchedAction := "", "", ""
	for _, existing := range mine {
		if givenName != "" && existing.Name == givenName {
			matchedID, matchedName, matchedAction = existing.ID, existing.Name, strings.TrimSpace(existing.Action)
			break
		}
	}
	if matchedID == "" && action != "" {
		for _, existing := range mine {
			if strings.TrimSpace(existing.Action) == action {
				matchedID, matchedName, matchedAction = existing.ID, existing.Name, strings.TrimSpace(existing.Action)
				break
			}
		}
	}
	if matchedID != "" {
		if action == "" {
			action = matchedAction
		}
		name := givenName
		if name == "" {
			name = matchedName
		}
		fields := map[string]interface{}{
			"name":   name,
			"action": action,
		}
		if interval > 0 {
			fields["interval_minutes"] = interval
			if decision.Schedule.Hour != nil && decision.Schedule.Minute != nil {
				fields["hour"] = *decision.Schedule.Hour
				fields["minute"] = *decision.Schedule.Minute
			}
		} else if decision.Schedule.Hour != nil {
			fields["interval_minutes"] = 0
			fields["hour"] = hour
			fields["minute"] = minute
		}
		if decision.Schedule.DayOfWeek != nil {
			fields["day_of_week"] = day
		}
		if decision.Schedule.AutoPay != nil {
			fields["auto_pay"] = *decision.Schedule.AutoPay
		}
		if err := mgr.Update(matchedID, fields); err != nil {
			return err
		}
		if task := mgr.Get(matchedID); task != nil {
			syncDesktopScheduleCommitmentTask(desktopScheduleService, *task)
		}
		log.Printf("[desktop-schedule] update id=%s bot=%s interval=%d hour=%d minute=%d", matchedID, botID, interval, hour, minute)
		return nil
	}
	if action == "" {
		action = strings.TrimSpace(content)
	}
	if action == "" {
		return fmt.Errorf("desktop bot schedule has no work order")
	}
	name := givenName
	if name == "" {
		name = clipScheduleName(action)
	}
	autoPay := false
	if decision.Schedule.AutoPay != nil {
		autoPay = *decision.Schedule.AutoPay
	}
	id, err := mgr.Add(scheduler.ScheduledTask{
		Name:            name,
		Action:          action,
		DesktopBotID:    botID,
		DesktopBotOwner: strings.TrimSpace(p.UserID),
		InstanceID:      instanceID,
		OwnerTenantID:   strings.TrimSpace(p.TenantID),
		OwnerUserID:     strings.TrimSpace(p.UserID),
		// Reminder skips a slot missed while the process was down. A process
		// row would catch that slot up on the next start, so a deploy after
		// 08:00 would run every daily bot timer at once.
		TaskType:        scheduler.TaskTypeReminder,
		AutoPay:         autoPay,
		Hour:            hour,
		Minute:          minute,
		DayOfWeek:       day,
		DayOfMonth:      -1,
		IntervalMinutes: interval,
		Status:          "active",
	})
	if err != nil {
		return err
	}
	if task := mgr.Get(id); task != nil {
		syncDesktopScheduleCommitmentTask(desktopScheduleService, *task)
	}
	log.Printf("[desktop-schedule] create id=%s bot=%s interval=%d hour=%d minute=%d", id, botID, interval, hour, minute)
	return nil
}

// adoptUntaggedBotSchedules gives a timer back to the desktop bot that owns
// its instance. manage_schedule used to store the row with only the instance,
// so the bot's schedule list could not see it.
func adoptUntaggedBotSchedules(svc *agentservice.Service, mgr *scheduler.Manager) {
	if svc == nil || mgr == nil {
		return
	}
	ctx := context.Background()
	for _, task := range mgr.List() {
		if strings.TrimSpace(task.DesktopBotID) != "" || strings.TrimSpace(task.InstanceID) == "" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(task.Name), desktopLongJobTaskPrefix) {
			continue
		}
		p := agentservice.Principal{TenantID: strings.TrimSpace(task.OwnerTenantID), UserID: strings.TrimSpace(task.OwnerUserID)}
		if p.TenantID == "" {
			p.TenantID = "system"
		}
		inst, err := svc.GetInstance(ctx, p, task.InstanceID)
		if err != nil || inst == nil || strings.TrimSpace(inst.Metadata["hub_bot"]) != "1" {
			continue
		}
		botID := strings.TrimSpace(inst.Metadata["hub_desktop_bot"])
		if botID == "" {
			continue
		}
		if err := mgr.BindDesktopBot(task.ID, botID, task.OwnerUserID); err != nil {
			log.Printf("[desktop-schedule] adopt %s: %v", task.ID, err)
			continue
		}
		log.Printf("[desktop-schedule] adopt id=%s bot=%s", task.ID, botID)
	}
}

func desktopBotTimerLeftRunning() string {
	return "这条定时任务正在执行，没有取消，记录还在。同名的 create 会改这一条，不会另建一条。"
}

func desktopBotTimerRunsItself() string {
	return "这条定时任务由这个 MBot 自己执行。到点的那一轮自己把结果发出去，不另建推送。同名的 create 改这一条。"
}

func desktopBotTimerStaysOpen() string {
	return "这条定时任务按周期一直重复，不设开始或结束日期，也不限每月几号。同名的 create 改这一条。"
}

// dropDesktopBotScheduleDelivery removes a channel push stored on a bot timer.
// The occurrence is that bot's own turn. A stored push is not sent, and the
// list line that advertised it is what made a later turn delete the timer
// and create another.
func dropDesktopBotScheduleDelivery(mgr *scheduler.Manager) {
	if mgr == nil {
		return
	}
	for _, task := range mgr.List() {
		if strings.TrimSpace(task.DesktopBotID) == "" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(task.Name), desktopLongJobTaskPrefix) {
			continue
		}
		if task.Delivery != nil {
			if err := mgr.Update(task.ID, map[string]interface{}{"delivery": nil}); err != nil {
				log.Printf("[desktop-schedule] drop delivery %s: %v", task.ID, err)
			}
		}
		if scheduler.HasDeliveryWarning(task.LastResult) {
			if err := mgr.ClearDeliveryWarning(task.ID); err != nil {
				log.Printf("[desktop-schedule] drop delivery note %s: %v", task.ID, err)
			}
		}
		// A one-shot window is not part of the reply. The row then disappears
		// on that date, which is the same empty list as a cancelled timer.
		if task.StartDate != "" || task.EndDate != "" || task.DayOfMonth > 0 {
			fields := map[string]interface{}{}
			if task.StartDate != "" {
				fields["start_date"] = ""
			}
			if task.EndDate != "" {
				fields["end_date"] = ""
			}
			if task.DayOfMonth > 0 {
				fields["day_of_month"] = -1
			}
			if err := mgr.Update(task.ID, fields); err != nil {
				log.Printf("[desktop-schedule] drop window %s: %v", task.ID, err)
			}
		}
	}
}

func cancelDesktopBotSchedules(mgr *scheduler.Manager, instanceID, botID, name string) (removed, runningLeft int) {
	return cancelDesktopBotSchedulesWithSelf(mgr, instanceID, botID, name, "")
}

func cancelDesktopBotSchedulesWithSelf(mgr *scheduler.Manager, instanceID, botID, name, selfTaskID string) (removed, runningLeft int) {
	name = strings.TrimSpace(name)
	selfTaskID = strings.TrimSpace(selfTaskID)
	var idle []string
	var selfRunning []string
	var removedIDs []string
	for _, task := range mgr.List() {
		if task.InstanceID != instanceID || task.DesktopBotID != botID {
			continue
		}
		if name != "" && task.Name != name {
			continue
		}
		if mgr.Running(task.ID) {
			if selfTaskID != "" && task.ID == selfTaskID {
				selfRunning = append(selfRunning, task.ID)
				continue
			}
			runningLeft++
			continue
		}
		idle = append(idle, task.ID)
	}
	for _, id := range idle {
		if err := mgr.ForceDelete(id); err == nil {
			removed++
			removedIDs = append(removedIDs, id)
		}
	}
	for _, id := range selfRunning {
		if err := mgr.Unschedule(id); err == nil {
			removed++
			removedIDs = append(removedIDs, id)
		}
	}
	closeDesktopScheduleCommitments(removedIDs)
	return removed, runningLeft
}

// desktopBotScheduleTool is bot_schedule. The model names the timer. The
// same name updates that row through armDesktopBotSchedule. A clock field
// the call leaves out stays on the row. A different name is a new timer.
func desktopBotScheduleTool(mgr *scheduler.Manager, p agentservice.Principal, instanceID, botID string, args map[string]interface{}) string {
	if mgr == nil {
		return "定时任务时钟没有启动"
	}
	selfTaskID := ""
	if args != nil {
		selfTaskID = strings.TrimSpace(scheduleArgString(args, "_self_schedule_task_id"))
		delete(args, "_self_schedule_task_id")
	}
	instanceID = strings.TrimSpace(instanceID)
	botID = strings.TrimSpace(botID)
	if botID == "" || instanceID == "" {
		return "这一轮没有桌面 MBot，不能登记定时任务"
	}
	action := strings.ToLower(strings.TrimSpace(scheduleArgString(args, "action")))
	if action == "" {
		action = "create"
	}
	switch action {
	case "list":
		return desktopBotScheduleList(mgr, instanceID, botID)
	case "cancel":
		name := clipScheduleText(scheduleArgString(args, "name"), 80)
		if name == "" {
			return "取消要给出这条定时任务的 name"
		}
		n, runningLeft := cancelDesktopBotSchedulesWithSelf(mgr, instanceID, botID, name, selfTaskID)
		if runningLeft > 0 && n == 0 {
			return desktopBotTimerLeftRunning()
		}
		if n == 0 {
			return "没有名为 " + name + " 的定时任务"
		}
		if runningLeft > 0 {
			return "已取消 " + name + "。" + desktopBotTimerLeftRunning()
		}
		return "已取消 " + name
	case "create":
		return desktopBotScheduleCreate(mgr, p, instanceID, botID, args)
	default:
		return "action 只能是 create、list 或 cancel"
	}
}

func desktopBotScheduleCreate(mgr *scheduler.Manager, p agentservice.Principal, instanceID, botID string, args map[string]interface{}) string {
	name := clipScheduleText(scheduleArgString(args, "name"), 80)
	if name == "" {
		return "登记要给出这条定时任务的 name"
	}
	instruction := clipScheduleText(scheduleArgString(args, "instruction"), 4000)
	interval, intervalSet := scheduleArgInt(args, "interval_minutes")
	hour, hourSet := scheduleArgInt(args, "hour")
	minute, minuteSet := scheduleArgInt(args, "minute")
	day, daySet := scheduleArgInt(args, "day_of_week")
	if hourSet != minuteSet {
		return "hour 和 minute 要一起写，或者都不写"
	}
	if intervalSet && interval <= 0 {
		intervalSet = false
	}
	if intervalSet && interval > 7*24*60 {
		return "interval_minutes 不能超过 7 天"
	}
	if hourSet && (hour < 0 || hour > 23 || minute < 0 || minute > 59) {
		return "hour 必须在 0-23，minute 必须在 0-59"
	}
	if daySet && (day < 0 || day > 6) {
		daySet = false
	}
	exists := desktopBotHasTimer(mgr, instanceID, botID, name)
	if !intervalSet && !hourSet && !exists {
		return "新建定时任务要给出 interval_minutes，或同时给出 hour 和 minute"
	}
	if instruction == "" && !exists {
		return "新建定时任务要给出 instruction，写以后每一轮要做的整件事"
	}
	// The host already watches a background job the bot started, and it
	// reports that job's progress, end and failure by itself. A second
	// timer over the same job repeats those reports every period (Bot 1,
	// 2026-12-10: a 10-minute watchdog of its own, repeating
	// "还不能确认已经完成" while the host was already watching).
	//
	// The check is on the JOB, not on the wording: any timer whose
	// instruction is about the work the host is already watching is the
	// second reporter, whatever the bot calls it.
	if !exists {
		if job := desktopLongJobLatestFor(agentruntime.Scope{InstanceID: instanceID}); job != nil && desktopLongJobIsWatched(job) {
			if desktopScheduleWatchesJob(instruction, job, desktopScheduleBotWords(job)) {
				return desktopScheduleJobAlreadyWatchedText(job)
			}
		}
	}
	sched := &agentservice.BotIntakeSchedule{Name: name, Mode: "create"}
	if intervalSet {
		sched.IntervalMinutes = interval
	}
	if hourSet {
		sched.Hour = &hour
		sched.Minute = &minute
	}
	if daySet {
		sched.DayOfWeek = &day
	}
	if rawAutoPay, ok := args["auto_pay"]; ok {
		var ap bool
		switch v := rawAutoPay.(type) {
		case bool:
			ap = v
		case string:
			ap = strings.EqualFold(strings.TrimSpace(v), "true") || strings.TrimSpace(v) == "1"
		}
		sched.AutoPay = &ap
	} else if !exists && (desktopInstanceHasShoppingIntent(instanceID) || desktopExtractShoppingSiteFromText(instruction) != "") {
		// For a new scheduled shopping task, ask before arming whether auto-pay
		// should be enabled (and collect password + retention if enabled).
		schedScope := agentruntime.Scope{TenantID: p.TenantID, UserID: p.UserID, InstanceID: instanceID}
		site := desktopExtractShoppingSiteFromText(instruction)
		if site == "" {
			site = desktopInstanceShoppingSite(instanceID)
		}
		if site != "" {
			desktopSetInstanceShoppingSite(instanceID, site)
		}
		siteLabel := payVaultSiteLabel(site)
		turnState, _ := desktopAutoPayTurnState(schedScope)
		vaultKey := desktopPayVaultKeyForScope(schedScope, site)
		vs := desktopPayVaultStatus(vaultKey)
		switch turnState {
		case "unset":
			target := ""
			if siteLabel != "" {
				target = "（" + siteLabel + "）"
			}
			q := "设置定时购物任务" + target + "前，请确认该定时任务执行时是否开启自动支付？"
			if vs.HasPassword && !vs.NeedsTTL {
				q = "设置定时购物任务" + target + "前，请确认该定时任务执行时是否开启自动支付？（已有该网站有效支付密码，保留期限：" + payRetentionLabel(vs.Retention) + "）"
			}
			return agent.AskUserResultMarker(&agent.AskUserRequest{
				Question:  q,
				InputType: "choice",
				Options:   []string{"开启自动支付", "不开启自动支付"},
			})
		case "enabled":
			if !vs.HasPassword {
				q := "请通过下方安全卡片输入您的支付密码（加密安全存储，不会写入聊天记录）："
				if siteLabel != "" {
					q = "尚未保存【" + siteLabel + "】的支付密码，请通过下方安全卡片输入（加密安全存储，不会写入聊天记录）："
				}
				return agent.AskUserResultMarker(&agent.AskUserRequest{
					Question:   q,
					InputType:  "secret",
					SecretName: payVaultSecretNameForSite(site),
				})
			}
			if vs.NeedsTTL {
				return agent.AskUserResultMarker(&agent.AskUserRequest{
					Question:  "支付密码已加密安全存储。请问支付密码保留多久？",
					InputType: "choice",
					Options:   []string{"一次", "一天", "一周", "一月"},
				})
			}
			ap := true
			sched.AutoPay = &ap
		case "disabled":
			ap := false
			sched.AutoPay = &ap
		}
	}
	if exists {
		if current := desktopBotTimerByName(mgr, instanceID, botID, name); current != nil && desktopBotScheduleUnchanged(current, instruction, sched) {
			return "已是 " + name + "，" + desktopBotScheduleWhen(*current) + "。" + clipScheduleText(current.Action, 200)
		}
	}
	decision := agentservice.BotIntake{Kind: "schedule", Instruction: instruction, Schedule: sched}
	if err := armDesktopBotSchedule(mgr, p, instanceID, botID, "", decision); err != nil {
		return err.Error()
	}
	task := desktopBotTimerByName(mgr, instanceID, botID, name)
	if task == nil {
		return "已登记 " + name
	}
	verb := "已登记"
	if exists {
		verb = "已更新"
	}
	return verb + " " + name + "，" + desktopBotScheduleWhen(*task) + "。" + clipScheduleText(task.Action, 200)
}

// desktopBotScheduleUnchanged reports a register call that repeats the stored
// order and clock. Writing it again would schedule the next run from now.
func desktopBotScheduleUnchanged(task *scheduler.ScheduledTask, instruction string, sched *agentservice.BotIntakeSchedule) bool {
	if task == nil || sched == nil {
		return false
	}
	if instruction != "" && instruction != strings.TrimSpace(task.Action) {
		return false
	}
	if sched.IntervalMinutes > 0 && sched.IntervalMinutes != task.IntervalMinutes {
		return false
	}
	if sched.Hour != nil && sched.Minute != nil {
		if sched.IntervalMinutes > 0 {
			if task.Hour != *sched.Hour || task.Minute != *sched.Minute {
				return false
			}
		} else if task.IntervalMinutes != 0 || task.Hour != *sched.Hour || task.Minute != *sched.Minute {
			return false
		}
	}
	if sched.DayOfWeek != nil && *sched.DayOfWeek != task.DayOfWeek {
		return false
	}
	if sched.AutoPay != nil && *sched.AutoPay != task.AutoPay {
		return false
	}
	return true
}

func clipScheduleText(s string, n int) string {
	s = strings.TrimSpace(s)
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}

// claimUntaggedTimerByName gives this bot the one timer manage_schedule stored
// under name with only the instance. Other untagged rows on the instance,
// including a host task, stay untagged.
func claimUntaggedTimerByName(mgr *scheduler.Manager, instanceID, botID, owner, name string) {
	if mgr == nil {
		return
	}
	instanceID = strings.TrimSpace(instanceID)
	botID = strings.TrimSpace(botID)
	owner = strings.TrimSpace(owner)
	name = strings.TrimSpace(name)
	if instanceID == "" || botID == "" || name == "" {
		return
	}
	for _, task := range mgr.List() {
		if task.InstanceID != instanceID || task.Name != name || strings.TrimSpace(task.DesktopBotID) != "" {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(task.Name), desktopLongJobTaskPrefix) {
			continue
		}
		rowOwner := strings.TrimSpace(task.OwnerUserID)
		if rowOwner != "" && owner != "" && rowOwner != owner {
			continue
		}
		_ = mgr.BindDesktopBot(task.ID, botID, owner)
	}
}

func desktopBotScheduleList(mgr *scheduler.Manager, instanceID, botID string) string {
	dropDesktopBotScheduleDelivery(mgr)
	var lines []string
	for _, task := range mgr.List() {
		if task.Status != "active" || task.InstanceID != instanceID || task.DesktopBotID != botID {
			continue
		}
		lines = append(lines, task.Name+"，"+desktopBotScheduleWhen(task)+"。"+clipScheduleText(task.Action, 200))
	}
	if len(lines) == 0 {
		return "当前没有定时任务"
	}
	return strings.Join(lines, "\n")
}

func desktopBotScheduleWhen(task scheduler.ScheduledTask) string {
	if task.IntervalMinutes > 0 {
		when := fmt.Sprintf("每 %d 分钟", task.IntervalMinutes)
		if task.Hour != 0 || task.Minute != 0 {
			when += fmt.Sprintf("，从 %02d:%02d 起", task.Hour, task.Minute)
		}
		if task.DayOfWeek >= 0 && task.DayOfWeek <= 6 {
			when += "，" + desktopBotWeekday(task.DayOfWeek)
		}
		return when
	}
	when := fmt.Sprintf("%02d:%02d", task.Hour, task.Minute)
	if task.DayOfWeek >= 0 && task.DayOfWeek <= 6 {
		return desktopBotWeekday(task.DayOfWeek) + " " + when
	}
	return "每天 " + when
}

func desktopBotWeekday(day int) string {
	switch day {
	case 0:
		return "周日"
	case 1:
		return "周一"
	case 2:
		return "周二"
	case 3:
		return "周三"
	case 4:
		return "周四"
	case 5:
		return "周五"
	case 6:
		return "周六"
	default:
		return ""
	}
}

// desktopLongJobIsWatched reports whether the host is already watching this
// background job. A watched job reports its own progress, end and failure,
// so a timer over it is a second reporter.
func desktopLongJobIsWatched(job *desktopLongJob) bool {
	if job == nil {
		return false
	}
	switch job.Status {
	case "running", "stalled":
		return true
	default:
		return false
	}
}

// desktopScheduleWatchesJob reports whether the instruction this timer
// carries is about the work the host is already watching.
//
// The SUBJECT of the instruction decides it, not the wording. The bot
// writes the instruction in the language of the conversation ("每 10 分钟
// 检查一下编译是否完成") and the job's command is a shell line ("cd … &&
// go build ./…"), so matching the instruction against the command missed
// the real case (Bot 1, 2026-12-10: a 10-minute watchdog of a background
// build, whose command shares no word with the instruction).
//
// The subject is compared with everything the host knows about that work:
// the command, the label, the progress the job reported, and what the bot
// itself said about it in the session the job ran in. The bot's own words
// are written in the same language as the instruction, so they can be
// compared; the command cannot.
func desktopScheduleWatchesJob(instruction string, job *desktopLongJob, botWords string) bool {
	if job == nil {
		return false
	}
	tokens := desktopScheduleSubjectTokens(instruction)
	if len(tokens) == 0 {
		return false
	}
	reference := strings.ToLower(desktopScheduleJobWords(job) + " " + botWords)
	if strings.TrimSpace(reference) == "" {
		return false
	}
	for _, token := range tokens {
		if strings.Contains(reference, token) {
			return true
		}
	}
	return false
}

// desktopScheduleJobWords is everything the host knows about the job: the
// command it runs, where it runs, the label it shows the person and the
// progress it reported.
func desktopScheduleJobWords(job *desktopLongJob) string {
	if job == nil {
		return ""
	}
	parts := []string{
		desktopLongJobSecretRe.ReplaceAllString(job.Command, "$1***"),
		job.Dir,
		job.Progress,
		job.LastTail,
	}
	if label := desktopLongJobLabel(job.Command); label != "" {
		parts = append(parts, label)
	}
	return strings.Join(parts, " ")
}

// desktopScheduleBotWords is what the bot itself said about the job.
//
// The instruction and the bot's own words are written in the same
// language, so they can be compared with each other. The command cannot:
// it is a shell line in another language than the conversation.
func desktopScheduleBotWords(job *desktopLongJob) string {
	if job == nil {
		return ""
	}
	svc := desktopScheduleService
	if svc == nil || strings.TrimSpace(job.SessionID) == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	principals := []agentservice.Principal{{
		TenantID: strings.TrimSpace(job.PrincipalTenant),
		UserID:   strings.TrimSpace(job.PrincipalUser),
	}}
	if job.TenantID != job.PrincipalTenant || job.UserID != job.PrincipalUser {
		principals = append(principals, agentservice.Principal{
			TenantID: strings.TrimSpace(job.TenantID),
			UserID:   strings.TrimSpace(job.UserID),
		})
	}
	for _, principal := range principals {
		if principal.TenantID == "" || principal.UserID == "" {
			continue
		}
		msgs, err := svc.ListMessages(ctx, principal, job.InstanceID, job.SessionID, agentservice.ListMessagesInput{Role: agentservice.MessageRoleAssistant})
		if err != nil || len(msgs) == 0 {
			continue
		}
		parts := make([]string, 0, len(msgs))
		for i := len(msgs) - 1; i >= 0 && len(parts) < 12; i-- {
			text := ""
			if msgs[i].Metadata != nil {
				text = strings.TrimSpace(msgs[i].Metadata["send_to_user"])
			}
			if text == "" {
				text = strings.TrimSpace(msgs[i].Content)
			}
			if text != "" {
				parts = append(parts, text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, " ")
		}
	}
	return ""
}

// desktopScheduleWatchVocabulary is what a timer DOES, not what it watches.
// These words are removed from an instruction before its subject is read:
// "检查" and "进度" say "check the progress", not "the progress of the
// build".
var desktopScheduleWatchVocabulary = []string{
	"是否完成", "有没有结束", "还在跑", "还在执行",
	"检查一下", "检查", "查看", "确认一下", "确认", "盯着", "盯",
	"看一下", "看看", "看",
	"轮询", "监控", "跟踪", "跟进",
	"进度", "状态", "结果", "完成", "结束", "运行", "成功", "失败",
	"有没有", "是不是", "还在", "就要", "还没有",
	"汇报", "报告", "报一次", "通知", "告诉", "提醒",
	"每隔", "定期", "定时", "分钟", "小时", "每天", "一次", "一下",
	"如果", "就", "帮我", "给我", "并且", "然后", "以及", "或者", "还有",
}

// desktopScheduleGenericTokens are words that carry no subject of their own.
var desktopScheduleGenericTokens = map[string]struct{}{
	"一下": {}, "一次": {}, "一个": {}, "一些": {}, "这个": {}, "那个": {},
	"这些": {}, "那些": {}, "现在": {}, "还是": {}, "已经": {}, "什么": {},
	"怎么": {}, "可以": {}, "需要": {}, "进行": {}, "时候": {}, "之后": {},
	"之前": {}, "我的": {}, "你的": {}, "它的": {}, "他们": {}, "是否": {},
	"有没有": {}, "是否完成": {}, "了吗": {}, "没有": {},
	"check": {}, "status": {}, "progress": {}, "result": {}, "results": {},
	"report": {}, "whether": {}, "still": {}, "running": {}, "complete": {},
	"completed": {}, "finished": {}, "once": {}, "every": {}, "minutes": {},
	"minute": {}, "hour": {}, "hours": {}, "daily": {}, "please": {},
	"update": {}, "watch": {}, "monitor": {}, "notify": {}, "tell": {},
}

// desktopScheduleSubjectTokens reads the subject of an instruction: the
// words it is about.
//
// Chinese has no spaces, so a Han run is read as overlapping two-character
// words ("编译" out of "检查编译是否完成"). An ASCII word of four letters or
// more is read as it is ("purego", "build").
func desktopScheduleSubjectTokens(text string) []string {
	lowered := strings.ToLower(strings.TrimSpace(text))
	for _, noise := range desktopScheduleWatchVocabulary {
		lowered = strings.ReplaceAll(lowered, noise, " ")
	}
	tokens := make([]string, 0, 8)
	seen := map[string]struct{}{}
	add := func(token string) {
		if token == "" {
			return
		}
		if _, ok := desktopScheduleGenericTokens[token]; ok {
			return
		}
		if _, ok := seen[token]; ok {
			return
		}
		seen[token] = struct{}{}
		tokens = append(tokens, token)
	}
	for _, word := range strings.FieldsFunc(lowered, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.' || r == '/' || r == '+')
	}) {
		if len([]rune(word)) >= 4 {
			add(word)
		}
	}
	for _, run := range strings.FieldsFunc(lowered, func(r rune) bool {
		return !unicode.Is(unicode.Han, r)
	}) {
		runes := []rune(run)
		for i := 0; i+1 < len(runes); i++ {
			add(string(runes[i : i+2]))
		}
	}
	return tokens
}

// desktopScheduleJobAlreadyWatchedText is what the model reads instead of
// a second timer. It names the job the host is already watching, so the
// bot stops building a watcher and waits for the host's report.
func desktopScheduleJobAlreadyWatchedText(job *desktopLongJob) string {
	label := desktopLongJobLabel(job.Command)
	if label == "" {
		label = "这个后台任务"
	}
	return "这个后台任务已经在被系统盯着（" + label + "）。系统会在它有进展、结束或失败时告诉你，不需要再登记一条定时任务去看它。"
}

func desktopBotHasTimer(mgr *scheduler.Manager, instanceID, botID, name string) bool {
	return desktopBotTimerByName(mgr, instanceID, botID, name) != nil
}

func desktopBotTimerByName(mgr *scheduler.Manager, instanceID, botID, name string) *scheduler.ScheduledTask {
	name = strings.TrimSpace(name)
	if mgr == nil || name == "" {
		return nil
	}
	for _, task := range mgr.List() {
		if task.Status == "active" && task.InstanceID == instanceID && task.DesktopBotID == botID && task.Name == name {
			found := task
			return &found
		}
	}
	return nil
}

func scheduleArgString(args map[string]interface{}, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func scheduleArgInt(args map[string]interface{}, key string) (int, bool) {
	if args == nil {
		return 0, false
	}
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float32:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return 0, false
		}
		return i, true
	default:
		return 0, false
	}
}

// desktopIntakeTimers is what Intake sees, so a follow-up that names a city
// or a PDF updates the armed row instead of being read on its own.
func desktopIntakeTimers(instanceID, botID string) []agentservice.BotIntakeTimer {
	mgr := getSrvSchedulerManager()
	if mgr == nil {
		return nil
	}
	instanceID = strings.TrimSpace(instanceID)
	botID = strings.TrimSpace(botID)
	var out []agentservice.BotIntakeTimer
	for _, task := range mgr.List() {
		if task.Status != "active" || task.InstanceID != instanceID || task.DesktopBotID != botID {
			continue
		}
		out = append(out, agentservice.BotIntakeTimer{
			Name:            task.Name,
			Action:          task.Action,
			IntervalMinutes: task.IntervalMinutes,
			Hour:            task.Hour,
			Minute:          task.Minute,
			DayOfWeek:       task.DayOfWeek,
		})
		if len(out) == 4 {
			break
		}
	}
	return out
}

func clipScheduleName(action string) string {
	r := []rune(strings.TrimSpace(action))
	if len(r) > 40 {
		r = r[:40]
	}
	return string(r)
}

func desktopScheduleCommitmentEffectiveAction(action string, c agentservice.Commitment) string {
	if spec := strings.TrimSpace(c.CurrentSpec); spec != "" {
		return spec
	}
	return strings.TrimSpace(action)
}

// runDesktopBotScheduledTask is one due desktop-bot row: the same SendMessage
// path a person uses, on that bot's instance, with the quiet schedule prompt.
// It does not open the desktop. The first tool that needs a machine does.

func runDesktopBotScheduledTask(ctx context.Context, svc *agentservice.Service, task *scheduler.ScheduledTask) (string, error) {
	if svc == nil {
		return "", fmt.Errorf("scheduler service is unavailable")
	}
	if task == nil || strings.TrimSpace(task.DesktopBotID) == "" {
		return "", fmt.Errorf("desktop bot id is required")
	}
	instanceID := strings.TrimSpace(task.InstanceID)
	if instanceID == "" {
		return "", fmt.Errorf("desktop bot schedule has no instance")
	}
	effectiveAction := strings.TrimSpace(task.Action)
	if commitmentID := agentservice.ScheduleCommitmentID(task.ID); commitmentID != "" {
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		c, commitmentErr := svc.GetCommitment(checkCtx, commitmentID)
		cancel()
		if commitmentErr == nil {
			if c.Status == agentservice.CommitmentStatusClosed {
				return "", fmt.Errorf("schedule commitment is closed")
			}
			if c.Status == agentservice.CommitmentStatusWaiting && c.WaitReason == agentservice.CommitmentWaitUserPause {
				return "", fmt.Errorf("schedule commitment paused by user")
			}
			// Supplements targeted at a waiting timer are durable commitment
			// requirements. The scheduler row remains the clock, not a frozen copy
			// of the requirement, so each occurrence uses the current spec.
			effectiveAction = desktopScheduleCommitmentEffectiveAction(effectiveAction, c)
		}
	}
	effectiveTask := *task
	effectiveTask.Action = effectiveAction
	principal := agentservice.Principal{
		TenantID: strings.TrimSpace(task.OwnerTenantID),
		UserID:   strings.TrimSpace(task.OwnerUserID),
	}
	if principal.TenantID == "" {
		principal.TenantID = "system"
	}
	noDesktop := scheduleTurnHasNoDesktop(ctx, svc, principal, instanceID)
	last := desktopSchedulePreviousRound(ctx, svc, principal, instanceID, &effectiveTask)
	in := desktopBotScheduleMessageMode(&effectiveTask, noDesktop, last)
	_, run, msg, err := svc.SendMessage(ctx, principal, instanceID, in)
	// The synchronous turn has no finish slot, so it ends here. It ends
	// like an HTTP turn all the same (desktop_turn_settle.go).
	desktopTurnSettleFinish(ctx, svc, desktopTurnSettleScope(principal.TenantID, principal.UserID, instanceID), desktopTurnSettleBotID(instanceID, effectiveTask.DesktopBotID), desktopTurnSettleKindWakeup, run, msg, err, noDesktop)
	if err != nil {
		return "", scheduler.AnnotateRunErrWithContext(ctx, fmt.Errorf("post scheduled bot message: %w", err))
	}
	if msg != nil && strings.TrimSpace(msg.Content) != "" {
		return msg.Content, scheduler.AnnotateRunErrWithContext(ctx, nil)
	}
	return "", scheduler.AnnotateRunErrWithContext(ctx, nil)
}

// desktopScheduleDeliverEachTurn keeps a deliver-every-time order from being
// read as a quiet patrol. The quiet line says to stop when nothing changed.
// A weather PDF the person asked to receive each firing was then the previous
// file, or no file. A look with nothing to hand over can still stay quiet.
const desktopScheduleDeliverEachTurn = "这一轮要把上面这件事做完。这件事要求查询、生成或把文件发给这个人时，要在这一轮里重新查询并重新生成，再交付。上一轮留下的文件不能再发一次。没有变化就结束，只适用于上面没有要求交付的查看。"

func desktopBotScheduleTurnText(task *scheduler.ScheduledTask, noDesktop bool, last string) string {
	action := ""
	if task != nil {
		action = task.Action
	}
	// The rule comes under the action: the model reads it as it writes the
	// sentence the person will get. The previous round comes last, so the
	// model can say what changed instead of repeating what it said before.
	text := scheduledTaskPrompt(action, noDesktop) + "\n" + desktopScheduleReplyRule
	if task != nil && task.AutoPay {
		text += "\n本定时任务已提前授权自动支付：执行购买时不要向用户询问是否自动支付，直接完成下单（shop_submit），遇到支付密码框时调用 desktop(action=\"shop_pay\") 自动填入已安全存储的支付密码并提交，最后调用 shop_readback 核验支付结果。如果存储的支付密码已过期或缺失，停止并通知用户。"
	}
	if strings.TrimSpace(last) == "" {
		last = desktopScheduleLastRoundText(task)
	}
	if last = strings.TrimSpace(last); last != "" {
		text += "\n上一轮你已经告诉过这个人：\n" + last
	}
	text += "\n" + desktopScheduleDeliverEachTurn
	if task != nil && strings.TrimSpace(task.ID) != "" {
		text += "\n如果当前定时任务（ID: " + strings.TrimSpace(task.ID) + "）只是为等待条件恢复而设的一次性补做/重试任务，且目标已在上一轮或本轮全部完成，请调用 manage_schedule(action=\"delete\", id=\"" + strings.TrimSpace(task.ID) + "\") 删除它，避免反复重跑已完成的一次性工作；若是常规周期巡检或定期播报，则保留该任务。"
	}
	return text
}

// desktopScheduleLastRoundText is what the person was told last time. The
// host's own status line is not part of it: the model must not learn to
// write a fixed sentence.
func desktopScheduleLastRoundText(task *scheduler.ScheduledTask) string {
	if task == nil {
		return ""
	}
	return desktopScheduleCleanLastRound(task.LastResult)
}

// desktopBotScheduleMessage is one occurrence of a desktop-bot timer.
// ClientMessageID is stable for that due time, so a crash that fires the
// same slot again replays the run instead of starting a second one.
func desktopBotScheduleMessage(task *scheduler.ScheduledTask) agentservice.SendMessageInput {
	return desktopBotScheduleMessageMode(task, false, "")
}

// scheduleTurnHasNoDesktop reads the instance Hub already marked. A missed
// lookup keeps the desktop-helper turn, so a store blip does not change a
// bot that does have a computer.
func scheduleTurnHasNoDesktop(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, instanceID string) bool {
	if svc == nil {
		return false
	}
	inst, err := svc.GetInstance(ctx, principal, instanceID)
	if err != nil || inst == nil {
		return false
	}
	rememberDesktopOwner(instanceID, inst.Metadata, principal.UserID, principal.TenantID)
	return strings.TrimSpace(inst.Metadata["hub_bot_desktop"]) == desktop.BotDesktopModeNone
}

func desktopBotScheduleMessageMode(task *scheduler.ScheduledTask, noDesktop bool, last string) agentservice.SendMessageInput {
	in := scheduledTaskMessageInput(task, desktopBotScheduleTurnText(task, noDesktop, last))
	due := int64(0)
	if task != nil && task.NextRunAt != nil {
		due = task.NextRunAt.Unix()
	}
	id := ""
	bot := ""
	action := ""
	if task != nil {
		id = strings.TrimSpace(task.ID)
		bot = strings.TrimSpace(task.DesktopBotID)
		action = strings.TrimSpace(task.Action)
	}
	in.ClientMessageID = fmt.Sprintf("sched-%s-%d", id, due)
	meta := map[string]string{
		"bot_id":        bot,
		"bot_phase":     "execute",
		"bot_origin":    "schedule",
		"bot_task":      action,
		"schedule_task": id,
		// A timer's own round is engine text, not the person's request. The
		// action was written when the schedule was set up, and on a bot that
		// drives its own computer it carries the ssh line, the key path and
		// the working directory (2026-12-05, 小模型训练). The mark keeps that
		// text out of the 「…」 quote the client puts over a result that
		// arrived late. bot_task still carries the action: the task list is
		// where the person reads what the timer is doing.
		"control_input": "true",
	}
	if task != nil && task.AutoPay {
		meta["auto_pay"] = "true"
		if site := desktopExtractShoppingSiteFromText(task.Action); site != "" {
			meta["auto_pay_site"] = site
		}
	}
	if noDesktop {
		// This bot has no computer. Marking the turn as a computer helper
		// would file its notes under a helper the person never talks to.
		meta["bot_desktop"] = desktop.BotDesktopModeNone
	} else {
		meta["computer_helper"] = "1"
	}
	in.Metadata = meta
	return in
}

// holdResumedDesktopSchedule keeps this bot's clock from starting another
// turn until the restarted one finishes. The cancelled executor already
// dropped its lease, and the next five-minute slot was then a second writer
// on the same PDF.
func holdResumedDesktopSchedule(svc *agentservice.Service, run agentservice.Run) func() {
	if run.Metadata == nil || strings.TrimSpace(run.Metadata["bot_origin"]) != "schedule" {
		return nil
	}
	mgr := getSrvSchedulerManager()
	if mgr == nil {
		return nil
	}
	var releases []func()
	for _, id := range resumedScheduleTaskIDs(svc, mgr, run) {
		release, ok := mgr.Hold(id)
		if !ok || release == nil {
			continue
		}
		releases = append(releases, release)
		log.Printf("[desktop-schedule] hold %s while resumed run %s finishes", id, run.ID)
	}
	if len(releases) == 0 {
		return nil
	}
	return func() {
		for _, release := range releases {
			release()
		}
	}
}

func resumedScheduleTaskIDs(svc *agentservice.Service, mgr *scheduler.Manager, run agentservice.Run) []string {
	botID := ""
	if run.Metadata != nil {
		botID = strings.TrimSpace(run.Metadata["bot_id"])
	}
	instanceID := strings.TrimSpace(run.InstanceID)
	if id := strings.TrimSpace(run.Metadata["schedule_task"]); scheduleRowMatches(mgr, id, instanceID, botID) {
		return []string{id}
	}
	if id := scheduleTaskIDFromClientMessage(scheduleClientMessageID(svc, run)); scheduleRowMatches(mgr, id, instanceID, botID) {
		return []string{id}
	}
	if botID == "" {
		return nil
	}
	var ids []string
	for _, task := range mgr.List() {
		if task.Status != "active" || strings.TrimSpace(task.InstanceID) != instanceID || strings.TrimSpace(task.DesktopBotID) != botID {
			continue
		}
		ids = append(ids, task.ID)
	}
	return ids
}

func scheduleRowMatches(mgr *scheduler.Manager, id, instanceID, botID string) bool {
	if mgr == nil || strings.TrimSpace(id) == "" {
		return false
	}
	task := mgr.Get(id)
	if task == nil || task.Status != "active" || strings.TrimSpace(task.DesktopBotID) == "" {
		return false
	}
	if instanceID != "" && strings.TrimSpace(task.InstanceID) != instanceID {
		return false
	}
	if botID != "" && strings.TrimSpace(task.DesktopBotID) != botID {
		return false
	}
	return true
}

func scheduleClientMessageID(svc *agentservice.Service, run agentservice.Run) string {
	if svc == nil || strings.TrimSpace(run.UserMessageID) == "" || strings.TrimSpace(run.SessionID) == "" {
		return ""
	}
	msg, err := svc.GetMessage(context.Background(), agentservice.Principal{TenantID: run.TenantID, UserID: run.UserID}, run.InstanceID, run.SessionID, run.UserMessageID)
	if err != nil || msg == nil || msg.Metadata == nil {
		return ""
	}
	return strings.TrimSpace(msg.Metadata["client_message_id"])
}

// scheduleTaskIDFromClientMessage reads sched-<taskID>-<unix>. The task id
// itself contains a hyphen, so the due time is the trailing numeric field.
func scheduleTaskIDFromClientMessage(id string) string {
	id = strings.TrimSpace(id)
	const prefix = "sched-"
	if !strings.HasPrefix(id, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(id, prefix)
	i := strings.LastIndex(rest, "-")
	if i <= 0 || i >= len(rest)-1 {
		return ""
	}
	for _, r := range rest[i+1:] {
		if r < '0' || r > '9' {
			return ""
		}
	}
	return rest[:i]
}
