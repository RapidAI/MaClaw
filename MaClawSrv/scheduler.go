package main

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

func scheduledTaskPrompt(action string, noDesktop bool) string {
	return desktopbot.RoutineQuietPromptFor(noDesktop) + "\n" + strings.TrimSpace(action)
}

// initScheduler starts the host clock. Desktop-bot rows always run: a chat
// message that Intake classifies as a schedule is stored here and fired
// here, including when the GUI is closed. MACLAW_ENABLE_SCHEDULER still
// gates every other row and the manage_schedule tool. The flag is not
// required for a desktop bot's own timer.
//
// Returns nil only when the task store cannot be opened.
func initScheduler(dataRoot string, svc *agentservice.Service, executor *agentservice.CoreAgentExecutor) *scheduler.Manager {
	// The step journal is not the scheduler. Bind it even when the flag is off,
	// and clear it when this process has no service database.
	if svc == nil {
		bindDesktopSteps(nil)
	} else {
		bindDesktopSteps(svc.DesktopStepper())
	}
	if executor != nil && svc != nil {
		executor.ScheduleDispatchSend = func(ctx context.Context, principal agentservice.Principal, channel string, targets []scheduler.DeliveryTarget, text string) error {
			return sendSrvScheduleDispatch(ctx, svc, principal, channel, targets, text)
		}
		executor.ScheduleDispatchFileSend = func(ctx context.Context, principal agentservice.Principal, channel string, targets []scheduler.DeliveryTarget, data []byte, fileName, mimeType string) error {
			return sendSrvScheduleDispatchFile(ctx, svc, principal, channel, targets, data, fileName, mimeType)
		}
		executor.ScheduleDispatchRun = func(ctx context.Context, principal agentservice.Principal, task *scheduler.ScheduledTask) (string, error) {
			return runSrvScheduledTaskAction(ctx, svc, executor, principal, task)
		}
		executor.DelegateSubtask = func(ctx context.Context, principal agentservice.Principal, task string) (string, error) {
			return runSrvDelegatedSubtask(ctx, svc, principal, task)
		}
		root := strings.TrimSpace(svc.DataRoot())
		if root == "" {
			root = strings.TrimSpace(dataRoot)
		}
		if n := executor.RecoverReviewedHostScheduleDispatchFire(root); n > 0 {
			log.Printf("[MaClawSrv] recovered %d semantic schedule dispatch fire worker(s)", n)
		}
	}

	enabled, err := getenvBoolStrict("MACLAW_ENABLE_SCHEDULER", false)
	if err != nil {
		log.Printf("[MaClawSrv] WARNING: MACLAW_ENABLE_SCHEDULER: %v", err)
		enabled = false
	}

	schPath := filepath.Join(dataRoot, "scheduled_tasks.json")
	var mgr *scheduler.Manager
	if svc != nil && svc.ScheduledTaskStore() != nil {
		// The JSON file is the pre-migration copy. Rows live in the service
		// database this worker already opened. One manager, not one per user.
		store := svc.ScheduledTaskStore()
		if n, impErr := scheduler.ImportLegacyTasksOnce(schPath, store); impErr != nil {
			log.Printf("[MaClawSrv] WARNING: scheduler import failed: %v", impErr)
		} else if n > 0 {
			log.Printf("[MaClawSrv] scheduler imported %d task(s); scheduled_tasks.json stays as the pre-migration file", n)
		}
		mgr, err = scheduler.NewManagerFromStore(store)
		schPath = "service database"
	} else {
		mgr, err = scheduler.NewManager(schPath)
	}
	if err != nil {
		log.Printf("[MaClawSrv] WARNING: scheduler init failed: %v", err)
		return nil
	}

	// Expose manage_schedule only with the general scheduler. im_message is
	// wired independently in main. The context handler binds each task to
	// the calling agent instance. A desktop bot turn stamps its bot id, so
	// this tool edits the same row as bot_schedule. That row fires as the bot.
	if enabled && executor != nil {
		executor.ScheduleHandler = newSrvManageScheduleHandler(svc, mgr)
		executor.ScheduleHandlerContext = func(_ context.Context, principal agentservice.Principal, instanceID string, args map[string]interface{}) string {
			if strings.TrimSpace(instanceID) == "" {
				return "定时任务必须绑定到当前 agent 实例"
			}
			return newSrvManageScheduleHandlerForCaller(svc, mgr, srvScheduleCaller{
				InstanceID: instanceID,
				TenantID:   principal.TenantID,
				UserID:     principal.UserID,
			})(args)
		}
	}

	setSrvSchedulerManager(mgr)
	if executor != nil {
		// The desktop-bot clock fires these rows with or without the general
		// scheduler. The working bot registers them through bot_schedule.
		executor.DesktopBotSchedule = func(_ context.Context, principal agentservice.Principal, instanceID, botID string, args map[string]interface{}) string {
			return desktopBotScheduleTool(mgr, principal, instanceID, botID, args)
		}
	}
	// Reconcile while the clock is stopped, then drop catch-up ids for rows
	// that reconcile removed. The ticker and the scheduler start after that,
	// so a watch whose bot is gone cannot fire once on the way up.
	bindDesktopLongJobService(svc)
	bindDesktopAgentService(svc)
	desktopScheduleService = svc
	if svc != nil {
		svc.CommitmentControlHandler = desktopScheduleCommitmentControl(mgr)
	}
	// The machine-condition check is installed after the other handlers so it
	// sees every wakeup first: a duty parked on a machine is continued by
	// the check itself, not by a person typing.
	installDesktopBlockerRecheckClock(svc)
	wakeupClock := desktopScheduleWakeupClockEnabled()
	if wakeupClock {
		// Chain after bindDesktopLongJobService so external_job wakeups keep
		// their handler and schedule_timer rows route to the timer clock.
		installDesktopScheduleWakeupClock(svc, mgr)
	}
	adoptUntaggedBotSchedules(svc, mgr)
	dropDesktopBotScheduleDelivery(mgr)
	syncDesktopScheduleCommitments(svc, mgr)
	mgr.SetOnChange(func() { syncDesktopScheduleCommitments(svc, mgr) })
	mgr.RefreshCatchUps(time.Now())
	startDesktopLongJobClock()
	if wakeupClock {
		// Desktop-bot timer rows are fired by durable commitment wakeups; the
		// manager loop must never start them, in either scheduler mode. Their
		// rows stay stored as the definition/read model and still receive
		// bookkeeping through RecordFired.
		mgr.SetEligible(desktopScheduleWakeupEligible(enabled))
		if enabled {
			log.Printf("[MaClawSrv] desktop-bot timers fire through commitment wakeups; general scheduler enabled (data: %s)", schPath)
		} else {
			log.Printf("[MaClawSrv] desktop-bot timers fire through commitment wakeups; other scheduled tasks stay idle until MACLAW_ENABLE_SCHEDULER=true (data: %s)", schPath)
		}
	} else if !enabled {
		// Other rows stay stored and keep their next-run time. Turning the
		// flag on later still fires the occurrence this clock did not take.
		mgr.SetEligible(desktopBotScheduleEligible)
		log.Printf("[MaClawSrv] desktop-bot clock started; other scheduled tasks stay idle until MACLAW_ENABLE_SCHEDULER=true (data: %s)", schPath)
	}
	taskExecutor := buildSrvScheduledTaskExecutor(svc, executor)
	mgr.StartWithExecutor(taskExecutor)
	if enabled {
		log.Printf("[MaClawSrv] scheduler started (data: %s)", schPath)
	}
	return mgr
}

// desktopBotScheduleEligible is the clock filter while the general
// scheduler is off. A desktop bot row has a bot id. Long-job watches also
// carry one; the executor tells those apart before starting a bot turn.
func desktopBotScheduleEligible(task *scheduler.ScheduledTask) bool {
	return task != nil && strings.TrimSpace(task.DesktopBotID) != ""
}

// buildSrvScheduledTaskExecutor creates a TaskExecutor for MaClawSrv.
// It uses the agentservice's message execution path to run scheduled tasks.
func buildSrvScheduledTaskExecutor(svc *agentservice.Service, executor *agentservice.CoreAgentExecutor) scheduler.TaskExecutor {
	// Cache the scheduler instance ID to avoid ListInstances on every tick.
	// Protected by mu since fireByID runs executors in concurrent goroutines.
	var (
		mu               sync.Mutex
		cachedInstanceID string
	)

	return func(ctx context.Context, task *scheduler.ScheduledTask) (string, error) {
		log.Printf("[MaClawSrv-Scheduler] firing task %s: %s", task.Name, scheduler.TruncateStr(task.Action, 100))
		if out, err, ok := desktopLongJobHandleScheduled(ctx, task); ok {
			return out, err
		}
		// A desktop bot timer is one bot turn. The GUI clock does not start
		// a second one. A row with no bot id keeps the general path.
		if task != nil && strings.TrimSpace(task.DesktopBotID) != "" {
			return runDesktopBotSchedule(ctx, svc, task)
		}

		principal, instanceID, err := srvScheduledTaskRunTarget(ctx, svc, executor, agentservice.Principal{}, task, &mu, &cachedInstanceID)
		if err != nil {
			return "", err
		}
		actionText := scheduledTaskPrompt(task.Action, scheduleTurnHasNoDesktop(ctx, svc, principal, instanceID))

		// SendMessage owns the session. PostMessage with an empty session id
		// fails before the agent starts.
		var run *agentservice.Run
		var msg *agentservice.Message
		if _, _, targetErr := instanceMessageTarget(ctx, svc, principal, instanceID); targetErr != nil {
			err = targetErr
		} else {
			_, run, msg, err = svc.SendMessage(ctx, principal, instanceID, scheduledTaskMessageInput(task, actionText))
		}
		if err != nil {
			// If the cached instance was deleted, clear cache and retry once.
			mu.Lock()
			cachedInstanceID = ""
			mu.Unlock()
			// Still attempt delivery of any partial text when the run aborted mid-flight.
			runErr := scheduler.AnnotateRunErrWithContext(ctx, fmt.Errorf("post scheduled task message: %w", err))
			if delErr := deliverScheduledTaskResult(svc, principal, task, "", runErr); delErr != nil {
				return scheduler.MergeDeliveryOutcome(task.Delivery, "", runErr, delErr)
			}
			return "", runErr
		}

		result := ""
		if msg != nil && msg.Content != "" {
			result = msg.Content
		}

		runID := ""
		if run != nil {
			runID = run.ID
		}
		log.Printf("[MaClawSrv-Scheduler] task %s completed (run=%s)", task.Name, runID)

		// Fold timeout/cancel so partial agent text can still be pushed.
		runErr := scheduler.AnnotateRunErrWithContext(ctx, nil)

		// Structured channel delivery (lansenger / weixin / telegram / qq).
		if delErr := deliverScheduledTaskResultForRun(svc, principal, task, result, runErr, runID); delErr != nil {
			log.Printf("[MaClawSrv-Scheduler] delivery failed: %v", delErr)
			return scheduler.MergeDeliveryOutcome(task.Delivery, result, runErr, delErr)
		}
		if runErr != nil {
			return result, runErr
		}
		return result, nil
	}
}

func sendSrvScheduleDispatchFile(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, channel string, targets []scheduler.DeliveryTarget, data []byte, fileName, mimeType string) error {
	if len(data) == 0 {
		return fmt.Errorf("file payload is empty")
	}
	if len(targets) == 0 {
		return fmt.Errorf("no delivery targets")
	}
	for _, target := range targets {
		if sendErr := deliverSrvIMFileToTarget(ctx, svc, principal, channel, target, data, fileName, mimeType, ""); sendErr != nil {
			return sendErr
		}
	}
	return nil
}

func sendSrvScheduleDispatch(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, channel string, targets []scheduler.DeliveryTarget, text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("message text is empty")
	}
	if len(targets) == 0 {
		return fmt.Errorf("no delivery targets")
	}
	send, err := newChannelSender(ctx, svc, principal, channel)
	if err != nil {
		return err
	}
	for _, target := range targets {
		if _, sendErr := send(ctx, target, text); sendErr != nil {
			return sendErr
		}
	}
	return nil
}

// srvScheduledTaskRunTarget returns the principal and instance that should run
// the task. A task with InstanceID runs on that instance. A legacy task with
// an empty InstanceID still uses the shared scheduler instance.
func srvScheduledTaskRunTarget(ctx context.Context, svc *agentservice.Service, executor *agentservice.CoreAgentExecutor, fallback agentservice.Principal, task *scheduler.ScheduledTask, mu *sync.Mutex, cachedInstanceID *string) (agentservice.Principal, string, error) {
	if svc == nil {
		return agentservice.Principal{}, "", fmt.Errorf("scheduler service is unavailable")
	}
	principal := fallback
	bound := task != nil && strings.TrimSpace(task.InstanceID) != ""
	if bound {
		if tenantID := strings.TrimSpace(task.OwnerTenantID); tenantID != "" {
			principal.TenantID = tenantID
		}
		if userID := strings.TrimSpace(task.OwnerUserID); userID != "" {
			principal.UserID = userID
		}
	} else if executor != nil {
		if tenantID := strings.TrimSpace(executor.LocalBashTenantID); tenantID != "" {
			principal.TenantID = tenantID
		}
		if userID := strings.TrimSpace(executor.LocalBashUserID); userID != "" {
			principal.UserID = userID
		}
	}
	if strings.TrimSpace(principal.TenantID) == "" {
		principal.TenantID = "system"
	}
	if strings.TrimSpace(principal.UserID) == "" {
		principal.UserID = "scheduler"
	}
	if bound {
		instanceID := strings.TrimSpace(task.InstanceID)
		if _, err := svc.GetInstance(ctx, principal, instanceID); err != nil {
			return principal, "", fmt.Errorf("scheduled task instance %s: %w", instanceID, err)
		}
		return principal, instanceID, nil
	}

	instanceID := ""
	if mu != nil && cachedInstanceID != nil {
		mu.Lock()
		instanceID = *cachedInstanceID
		mu.Unlock()
	}
	if instanceID == "" {
		instances, _ := svc.ListInstances(ctx, principal)
		for _, inst := range instances {
			if inst.Metadata != nil && inst.Metadata["purpose"] == "scheduler" {
				instanceID = inst.ID
				break
			}
		}
		if instanceID == "" {
			inst, err := svc.CreateInstance(ctx, principal, agentservice.CreateInstanceInput{
				Name:     "Scheduled Tasks",
				Metadata: map[string]string{"purpose": "scheduler"},
			})
			if err != nil {
				return principal, "", fmt.Errorf("create scheduler instance: %w", err)
			}
			instanceID = inst.ID
		}
		if mu != nil && cachedInstanceID != nil {
			mu.Lock()
			*cachedInstanceID = instanceID
			mu.Unlock()
		}
	}
	return principal, instanceID, nil
}

func runSrvScheduledTaskAction(ctx context.Context, svc *agentservice.Service, executor *agentservice.CoreAgentExecutor, principal agentservice.Principal, task *scheduler.ScheduledTask) (string, error) {
	if task == nil {
		return "", fmt.Errorf("scheduled task is nil")
	}
	principal, instanceID, err := srvScheduledTaskRunTarget(ctx, svc, executor, principal, task, nil, nil)
	if err != nil {
		return "", err
	}
	actionText := scheduledTaskPrompt(task.Action, scheduleTurnHasNoDesktop(ctx, svc, principal, instanceID))
	instanceID, metadata, targetErr := instanceMessageTarget(ctx, svc, principal, instanceID)
	if targetErr != nil {
		return "", scheduler.AnnotateRunErrWithContext(ctx, fmt.Errorf("post scheduled task message: %w", targetErr))
	}
	desktopUserID, desktopTenantID := rememberDesktopOwner(instanceID, metadata, principal.UserID, principal.TenantID)
	endUnattended := markDesktopUnattended(instanceID)
	defer endUnattended()
	releaseDesktop := occupyUserDesktop(ctx, desktopTenantID, desktopUserID, instanceID)
	defer releaseDesktop()
	_, _, msg, err := svc.SendMessage(ctx, principal, instanceID, scheduledTaskMessageInput(task, actionText))
	if err != nil {
		return "", scheduler.AnnotateRunErrWithContext(ctx, fmt.Errorf("post scheduled task message: %w", err))
	}
	if msg != nil {
		return msg.Content, scheduler.AnnotateRunErrWithContext(ctx, nil)
	}
	return "", scheduler.AnnotateRunErrWithContext(ctx, nil)
}

// scheduledTaskMessageInput keeps one session per task. An empty session id
// makes PostMessage reject the turn before the agent starts.
func scheduledTaskMessageInput(task *scheduler.ScheduledTask, content string) agentservice.SendMessageInput {
	in := agentservice.SendMessageInput{Content: content}
	if task != nil {
		if id := strings.TrimSpace(task.ID); id != "" {
			in.ClientSessionKey = "schedule:" + id
		}
	}
	return in
}

func runSrvDelegatedSubtask(ctx context.Context, svc *agentservice.Service, principal agentservice.Principal, task string) (string, error) {
	task = strings.TrimSpace(task)
	if task == "" {
		return "", fmt.Errorf("host_delegate_task_required")
	}
	if svc == nil {
		return "", fmt.Errorf("host_delegate_runner_unavailable")
	}
	if strings.TrimSpace(principal.TenantID) == "" {
		principal.TenantID = "system"
	}
	if strings.TrimSpace(principal.UserID) == "" {
		principal.UserID = "delegate"
	}
	instances, _ := svc.ListInstances(ctx, principal)
	instanceID := ""
	for _, inst := range instances {
		if inst.Metadata != nil && inst.Metadata["purpose"] == "delegate" {
			instanceID = inst.ID
			break
		}
	}
	if instanceID == "" {
		inst, err := svc.CreateInstance(ctx, principal, agentservice.CreateInstanceInput{
			Name:     "Delegated Subtasks",
			Metadata: map[string]string{"purpose": "delegate"},
		})
		if err != nil {
			return "", fmt.Errorf("create delegate instance: %w", err)
		}
		instanceID = inst.ID
	}
	// PostMessage needs a real session: an empty id never resolves, so every
	// delegate_task call failed with "session not found". One fresh session
	// per subtask keeps child turns from sharing history.
	sess, err := svc.CreateSession(ctx, principal, instanceID, agentservice.CreateSessionInput{
		Title:    "Delegated Subtask",
		Metadata: map[string]string{"purpose": "delegate"},
	})
	if err != nil {
		return "", fmt.Errorf("create delegate session: %w", err)
	}
	actionText := fmt.Sprintf("[委派子任务] 这是一次必须在本回合完成的子任务，不会再委派。请直接执行并返回结果：\n%s", task)
	_, msg, err := svc.PostMessage(ctx, principal, instanceID, sess.ID, agentservice.PostMessageInput{
		Content:  actionText,
		Metadata: map[string]string{"delegate_child": "1"},
	})
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			return "", fmt.Errorf("host_delegate_timeout")
		}
		return "", err
	}
	if msg == nil {
		return "", fmt.Errorf("host_delegate_empty")
	}
	return msg.Content, nil
}
