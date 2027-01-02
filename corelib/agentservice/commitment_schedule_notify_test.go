package agentservice

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScheduleCommitmentReopenedToTimerStillDeliversUserSupplementedAndNonSilentRuns(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	var delivered []string
	svc.CommitmentNotificationDeliverer = func(_ context.Context, n NotificationOutbox, _ Commitment, sendToUser string) error {
		delivered = append(delivered, n.ID+"|"+n.Kind+"|"+sendToUser)
		return nil
	}

	makeScheduleCommitment := func(id string) Commitment {
		c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
			MessageID: "schedule-series:" + id,
			TenantID:  p.TenantID,
			UserID:    p.UserID,
			BotID:     inst.ID,
			SessionID: sess.ID,
			Title:     "coast-cycling-push-retry",
			Request:   "push repo",
		})
		if err != nil {
			t.Fatalf("create commitment %s: %v", id, err)
		}
		return c
	}

	runFinishAndReopen := func(c Commitment, runID, userMsgID, assistContent, sendToUser string, addSupplement bool) {
		epoch, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-test", time.Minute)
		if err != nil {
			t.Fatalf("BeginExecution: %v", err)
		}
		lease, err := store.ActiveLeaseForRun(ctx, runID)
		if err != nil {
			t.Fatalf("ActiveLeaseForRun: %v", err)
		}
		now := time.Now().UTC()
		userMsg := Message{
			ID:         userMsgID,
			SessionID:  sess.ID,
			TenantID:   p.TenantID,
			UserID:     p.UserID,
			InstanceID: inst.ID,
			Role:       MessageRoleUser,
			Content:    "这一轮是例行检查",
			Metadata:   map[string]string{"client_message_id": "sched-" + runID, "bot_origin": "schedule"},
			CreatedAt:  now,
		}
		if err := store.SaveMessage(userMsg); err != nil {
			t.Fatalf("SaveMessage user: %v", err)
		}
		assistID := "msg_" + runID
		assistMsg := Message{
			ID:         assistID,
			SessionID:  sess.ID,
			TenantID:   p.TenantID,
			UserID:     p.UserID,
			InstanceID: inst.ID,
			Role:       MessageRoleAssistant,
			Content:    assistContent,
			Metadata:   map[string]string{"send_to_user": sendToUser},
			CreatedAt:  now,
		}
		if err := store.SaveMessage(assistMsg); err != nil {
			t.Fatalf("SaveMessage assistant: %v", err)
		}
		run := Run{
			ID:                 runID,
			TenantID:           p.TenantID,
			UserID:             p.UserID,
			InstanceID:         inst.ID,
			SessionID:          sess.ID,
			UserMessageID:      userMsgID,
			AssistantMessageID: assistID,
			Status:             RunStatusRunning,
			Metadata:           map[string]string{"bot_origin": "schedule", "schedule_task": "task-1"},
			StartedAt:          now,
		}
		if err := store.SaveRun(run); err != nil {
			t.Fatalf("SaveRun: %v", err)
		}
		if addSupplement {
			if _, err := svc.AppendRunSupplement(ctx, p, inst.ID, runID, "过期了，重新请求github授权"); err != nil {
				t.Fatalf("AppendRunSupplement: %v", err)
			}
			// Simulate the executor loop consuming the supplement before finishing.
			applied := svc.takePendingRunSupplements(runID)
			if len(applied) == 0 {
				t.Fatalf("expected supplement to be consumed by loop")
			}
			svc.recordRunSupplementRequirementOutcome(runID, applied, "requirement_applied", 1)
			svc.reapRunSupplements(runID)
		}
		run.Status = RunStatusSucceeded
		if err := store.SaveRun(run); err != nil {
			t.Fatalf("SaveRun terminal: %v", err)
		}
		if err := store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", "receipt", ""); err != nil {
			t.Fatalf("FinishExecutionLeaseWithVerification: %v", err)
		}
		if err := store.ReopenScheduleCommitmentAfterRun(ctx, c.ID, epoch); err != nil {
			t.Fatalf("ReopenScheduleCommitmentAfterRun: %v", err)
		}
		svc.queueCommitmentRunNotification(store, lease, &run)
	}

	// Case 1: User interactively supplemented a running scheduled occurrence.
	c1 := makeScheduleCommitment("commitment_schedule_test-supp")
	runFinishAndReopen(c1, "run_sched_supp", "umsg_1",
		"旧的授权码已过期，我重新拿了一个新的：E351-E27A",
		"旧的授权码已过期，我重新拿了一个新的：E351-E27A",
		true)

	// Case 2: Non-supplemented scheduled occurrence that produced a real report.
	c2 := makeScheduleCommitment("commitment_schedule_test-news")
	runFinishAndReopen(c2, "run_sched_news", "umsg_2",
		"新的授权码：746B-C59C，十五分钟内有效。",
		"新的授权码：746B-C59C，十五分钟内有效。",
		false)

	// Case 3: Silenced scheduled occurrence (empty content & empty send_to_user).
	c3 := makeScheduleCommitment("commitment_schedule_test-silent")
	runFinishAndReopen(c3, "run_sched_silent", "umsg_3", "", "", false)

	// Case 4: NO_UPDATE scheduled occurrence.
	c4 := makeScheduleCommitment("commitment_schedule_test-noupdate")
	runFinishAndReopen(c4, "run_sched_noupdate", "umsg_4", "NO_UPDATE", "NO_UPDATE", false)

	// Case 5: Scheduled occurrence whose outcome_results is NO_UPDATE and
	// send_to_user is empty, even if raw Content holds internal self-critique.
	c5 := makeScheduleCommitment("commitment_schedule_test-selfcritique")
	{
		runID := "run_sched_critique"
		epoch, err := store.BeginExecution(ctx, c5.ID, runID, "maclawsrv", "worker-test", time.Minute)
		if err != nil {
			t.Fatalf("BeginExecution c5: %v", err)
		}
		lease, err := store.ActiveLeaseForRun(ctx, runID)
		if err != nil {
			t.Fatalf("ActiveLeaseForRun c5: %v", err)
		}
		now := time.Now().UTC()
		_ = store.SaveMessage(Message{ID: "umsg_5", SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleUser, Content: "例行检查", Metadata: map[string]string{"client_message_id": "sched-" + runID, "bot_origin": "schedule"}, CreatedAt: now})
		_ = store.SaveMessage(Message{ID: "msg_" + runID, SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleAssistant, Content: "这里应只回 NO_UPDATE，却写了别的。", Metadata: map[string]string{"send_to_user": "", "outcome_results": "NO_UPDATE"}, CreatedAt: now})
		run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, UserMessageID: "umsg_5", AssistantMessageID: "msg_" + runID, Status: RunStatusSucceeded, Metadata: map[string]string{"bot_origin": "schedule", "schedule_task": "task-1"}, StartedAt: now}
		_ = store.SaveRun(run)
		_ = store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", "receipt", "")
		_ = store.ReopenScheduleCommitmentAfterRun(ctx, c5.ID, epoch)
		svc.queueCommitmentRunNotification(store, lease, &run)
	}

	// Case 6: Restart-resumed supplemented run (metadata carries
	// user_supplemented="1" even when in-memory supplements map is empty).
	c6 := makeScheduleCommitment("commitment_schedule_test-resumed-supp")
	{
		runID := "run_sched_resumed_supp"
		epoch, err := store.BeginExecution(ctx, c6.ID, runID, "maclawsrv", "worker-test", time.Minute)
		if err != nil {
			t.Fatalf("BeginExecution c6: %v", err)
		}
		lease, err := store.ActiveLeaseForRun(ctx, runID)
		if err != nil {
			t.Fatalf("ActiveLeaseForRun c6: %v", err)
		}
		now := time.Now().UTC()
		_ = store.SaveMessage(Message{ID: "umsg_6", SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleUser, Content: "服务刚重启，这项任务接着做。", Metadata: map[string]string{"client_message_id": "sched-" + runID, "bot_origin": "schedule"}, CreatedAt: now})
		_ = store.SaveMessage(Message{ID: "msg_" + runID, SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleAssistant, Content: "重启后已拿到新授权码：ABCD-1234", Metadata: map[string]string{"send_to_user": "重启后已拿到新授权码：ABCD-1234"}, CreatedAt: now})
		run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, UserMessageID: "umsg_6", AssistantMessageID: "msg_" + runID, Status: RunStatusSucceeded, Metadata: map[string]string{"bot_origin": "schedule", "schedule_task": "task-1", "user_supplemented": "1"}, StartedAt: now}
		_ = store.SaveRun(run)
		_ = store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", "receipt", "")
		_ = store.ReopenScheduleCommitmentAfterRun(ctx, c6.ID, epoch)
		svc.queueCommitmentRunNotification(store, lease, &run)
	}

	// Case 7: User-answered recovery run (bot_origin="recovery") on a recurring
	// schedule commitment (commitment_schedule_*) that succeeds and reopens to
	// timer waiting must still deliver its follow-up to chat.
	c7, err := store.UpsertScheduleCommitment(ctx, ScheduleCommitmentProjectionInput{
		TaskID:     "task-recovery-7",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		BotID:      inst.ID,
		Title:      "coast-cycling-push-retry",
		Request:    "push repo",
		NextWakeAt: time.Now().UTC().Add(15 * time.Minute),
	})
	if err != nil {
		t.Fatalf("UpsertScheduleCommitment c7: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET session_id=? WHERE id=?`, sess.ID, c7.ID); err != nil {
		t.Fatalf("set session_id c7: %v", err)
	}
	{
		runID := "run_sched_recovery_answer"
		epoch, err := store.BeginExecution(ctx, c7.ID, runID, "maclawsrv", "worker-test", time.Minute)
		if err != nil {
			t.Fatalf("BeginExecution c7: %v", err)
		}
		lease, err := store.ActiveLeaseForRun(ctx, runID)
		if err != nil {
			t.Fatalf("ActiveLeaseForRun c7: %v", err)
		}
		now := time.Now().UTC()
		_ = store.SaveMessage(Message{ID: "umsg_7", SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleUser, Content: "过期了，重新请求github授权", Metadata: map[string]string{"client_message_id": "commitment-answer:" + c7.ID + ":wake_1", "bot_origin": "recovery"}, CreatedAt: now})
		_ = store.SaveMessage(Message{ID: "msg_" + runID, SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleAssistant, Content: "新授权码已生成：WXYZ-9999", Metadata: map[string]string{"send_to_user": "新授权码已生成：WXYZ-9999"}, CreatedAt: now})
		run := Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, UserMessageID: "umsg_7", AssistantMessageID: "msg_" + runID, Status: RunStatusSucceeded, Metadata: map[string]string{"bot_origin": "recovery"}, StartedAt: now}
		_ = store.SaveRun(run)
		_ = store.FinishExecutionLeaseWithVerification(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, "", "receipt", "")
		_ = store.ReopenScheduleCommitmentAfterRun(ctx, c7.ID, epoch)
		svc.queueCommitmentRunNotification(store, lease, &run)
	}

	if len(delivered) != 4 {
		t.Fatalf("delivered count = %d (%v), want 4 (supplemented + non-silent + resumed-supplemented + recovery-answer)", len(delivered), delivered)
	}
	if !strings.Contains(delivered[0], "E351-E27A") {
		t.Fatalf("first delivery = %q, want E351-E27A", delivered[0])
	}
	if !strings.Contains(delivered[1], "746B-C59C") {
		t.Fatalf("second delivery = %q, want 746B-C59C", delivered[1])
	}
	if !strings.Contains(delivered[2], "ABCD-1234") {
		t.Fatalf("third delivery = %q, want ABCD-1234", delivered[2])
	}
	if !strings.Contains(delivered[3], "WXYZ-9999") {
		t.Fatalf("fourth delivery = %q, want WXYZ-9999", delivered[3])
	}
}

func TestIsScheduledRestartRunMultiHopLineage(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := &Service{store: store}
	now := time.Now().UTC()

	rootSched := Run{
		ID: "run_root_sched", TenantID: "t1", UserID: "u1", InstanceID: "inst1", SessionID: "s1",
		Status: RunStatusSucceeded, Metadata: map[string]string{"bot_origin": "schedule"}, StartedAt: now,
	}
	hop1 := Run{
		ID: "run_hop1", TenantID: "t1", UserID: "u1", InstanceID: "inst1", SessionID: "s1",
		Status: RunStatusSucceeded, Metadata: map[string]string{"source_run_id": rootSched.ID, "control_input": "true"}, StartedAt: now,
	}
	hop2 := Run{
		ID: "run_hop2", TenantID: "t1", UserID: "u1", InstanceID: "inst1", SessionID: "s1",
		Status: RunStatusRunning, Metadata: map[string]string{"restart_from": hop1.ID, "control_input": "true"}, StartedAt: now,
	}
	interactive := Run{
		ID: "run_interactive", TenantID: "t1", UserID: "u1", InstanceID: "inst1", SessionID: "s2",
		Status: RunStatusRunning, Metadata: map[string]string{"bot_task": "帮我查一下天气"}, StartedAt: now,
	}
	for _, r := range []Run{rootSched, hop1, hop2, interactive} {
		if err := store.SaveRun(r); err != nil {
			t.Fatalf("SaveRun %s: %v", r.ID, err)
		}
	}

	if !svc.isScheduledRestartRun(rootSched) {
		t.Fatal("root schedule run must be detected")
	}
	if !svc.isScheduledRestartRun(hop2) {
		t.Fatal("2-hop child of schedule run (source_run_id -> restart_from) must be detected")
	}
	if !svc.isScheduledRestartRun(Run{ID: "run_comm", Metadata: map[string]string{"commitment_id": "commitment_schedule_abc"}}) {
		t.Fatal("commitment_schedule_* metadata must be detected")
	}
	if svc.isScheduledRestartRun(interactive) {
		t.Fatal("interactive user run must NOT be classified as scheduled")
	}
}
