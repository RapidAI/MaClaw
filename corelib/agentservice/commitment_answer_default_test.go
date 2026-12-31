package agentservice

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWaitingPolicyAndDefaultAnswerComeFromTheAsk(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	question := "这次用哪个路径？"
	// The deadline has already passed so the wakeup is due the way it is in
	// production; a future deadline is not allowed to apply.
	askedAt := time.Now().UTC().Add(-12 * time.Minute)
	assistant := Message{
		ID:         "msg_default_ask",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    question,
		Metadata: map[string]string{
			metaAskUserQuestion:       question,
			metaAskUserInputType:      "choice",
			metaAskUserOptionsJSON:    "[" + strconv.Quote("继续用 InferX") + "," + strconv.Quote("先观察") + "]",
			metaAskUserRequirement:    AnswerRequirementDefaultable,
			metaAskUserDefaultAnswer:  "继续用 InferX",
			metaAskUserAskedAt:        strconv.FormatInt(askedAt.Unix(), 10),
			metaAskUserDefaultApplyAt: strconv.FormatInt(askedAt.Add(10*time.Minute).Unix(), 10),
		},
	}
	if err := store.SaveMessage(assistant); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-default-policy",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "整理周报",
		Request:   "帮我整理周报",
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET status=?,wait_reason=? WHERE id=?", CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatalf("park: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_default", CommitmentID: c.ID, RunID: "run_default", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:                 "run_default",
		TenantID:           p.TenantID,
		UserID:             p.UserID,
		InstanceID:         inst.ID,
		SessionID:          sess.ID,
		AssistantMessageID: assistant.ID,
		Status:             RunStatusPaused,
	}
	svc.syncCommitmentOpenQuestion(store, lease, run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.AnswerRequirement != AnswerRequirementDefaultable || got.DefaultAnswer != "继续用 InferX" {
		t.Fatalf("policy = (%q,%q), want defaultable with the declared option", got.AnswerRequirement, got.DefaultAnswer)
	}
	if got.DefaultApplyAt.IsZero() || got.DefaultApplyAt.Sub(askedAt.Add(10*time.Minute)).Abs() > time.Second {
		t.Fatalf("default apply at = %v, want askedAt+10m", got.DefaultApplyAt)
	}

	// The projection carries the contract so the task list can show the
	// default choice and its countdown.
	items, err := svc.ListCommitmentProjectionsForPrincipal(ctx, p, 10)
	if err != nil {
		t.Fatalf("ListCommitmentProjectionsForPrincipal: %v", err)
	}
	var proj *CommitmentProjection
	for i := range items {
		if items[i].ID == c.ID {
			proj = &items[i]
			break
		}
	}
	if proj == nil || proj.PendingAsk == nil {
		t.Fatalf("projection missing pending ask: %#v", items)
	}
	if proj.AnswerRequirement != AnswerRequirementDefaultable || proj.DefaultAnswer != "继续用 InferX" {
		t.Fatalf("projection policy = (%q,%q)", proj.AnswerRequirement, proj.DefaultAnswer)
	}
	if proj.PendingAsk.Requirement != AnswerRequirementDefaultable || proj.PendingAsk.DefaultAnswer != "继续用 InferX" {
		t.Fatalf("pending ask policy = (%q,%q)", proj.PendingAsk.Requirement, proj.PendingAsk.DefaultAnswer)
	}
	if proj.PendingAsk.DefaultApplyAt.IsZero() || proj.PendingAsk.AskedAt.IsZero() {
		t.Fatalf("pending ask times = asked:%v apply:%v, want both set", proj.PendingAsk.AskedAt, proj.PendingAsk.DefaultApplyAt)
	}

	if !svc.ensureDefaultAnswerWakeup(ctx, store, got) {
		t.Fatal("a defaultable wait must plan the default-answer wakeup")
	}
	var payloadRaw string
	if err := store.db.QueryRowContext(ctx, "SELECT payload_json FROM wakeups WHERE commitment_id=? AND reason=?", c.ID, CommitmentAnswerDefaultReason).Scan(&payloadRaw); err != nil {
		t.Fatalf("default wakeup missing: %v", err)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatalf("decode wakeup payload: %v", err)
	}
	if payload["default_answer"] != "继续用 InferX" || payload["requirement"] != AnswerRequirementDefaultable {
		t.Fatalf("wakeup payload = %#v", payload)
	}
	if payload["apply_at"] != strconv.FormatInt(got.DefaultApplyAt.Unix(), 10) {
		t.Fatalf("wakeup apply_at = %q, want the commitment deadline %d", payload["apply_at"], got.DefaultApplyAt.Unix())
	}

	if err := svc.executeDefaultAnswerWakeup(ctx, store, got, Wakeup{ID: "wk_default", Payload: payloadRaw}); err != nil {
		t.Fatalf("executeDefaultAnswerWakeup: %v", err)
	}
	after, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment after default: %v", err)
	}
	if after.AnswerRequirement != AnswerRequirementRequired || after.DefaultAnswer != "" || !after.DefaultApplyAt.IsZero() {
		t.Fatalf("policy after default = (%q,%q,%v), want cleared", after.AnswerRequirement, after.DefaultAnswer, after.DefaultApplyAt)
	}
	var answerPayloadRaw string
	if err := store.db.QueryRowContext(ctx, "SELECT payload_json FROM wakeups WHERE commitment_id=? AND reason='question_answered' AND payload_json LIKE '%answer_source%'", c.ID).Scan(&answerPayloadRaw); err != nil {
		t.Fatalf("question_answered wakeup missing: %v", err)
	}
	var answerPayload map[string]string
	if err := json.Unmarshal([]byte(answerPayloadRaw), &answerPayload); err != nil {
		t.Fatalf("decode answer payload: %v", err)
	}
	if answerPayload["answer_source"] != "default" || answerPayload["answer"] != "继续用 InferX" {
		t.Fatalf("answer payload = %#v, want the default with default provenance", answerPayload)
	}
	var applied int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=?", c.ID, commitmentEventAnswerDefaultApplied).Scan(&applied); err != nil {
		t.Fatalf("count applied events: %v", err)
	}
	if applied != 1 {
		t.Fatalf("answer_default_applied events = %d, want 1", applied)
	}
	var notices int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM notification_outbox WHERE id=?", "notice:answer-default:"+c.ID).Scan(&notices); err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if notices != 1 {
		t.Fatalf("default-answer notifications = %d, want 1", notices)
	}
	snapshot, err := store.CommitmentMetricsSnapshot(ctx)
	if err != nil {
		t.Fatalf("CommitmentMetricsSnapshot: %v", err)
	}
	if snapshot.DefaultableQuestionsOfferedTotal != 1 || snapshot.DefaultAnswersAppliedTotal != 1 || snapshot.DefaultAnswersSkippedTotal != 0 || snapshot.DefaultAnswerAppliedRate != 1 {
		t.Fatalf("metrics = %+v, want 1 offered / 1 applied / 0 skipped / rate 1", snapshot)
	}
}

func TestWaitingPolicySurvivesARunWithoutANewQuestion(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	plain := Message{
		ID: "msg_plain_report", SessionID: sess.ID, TenantID: p.TenantID,
		UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleAssistant,
		Content: "进度汇报：还在等你的回复。", Metadata: map[string]string{},
	}
	if err := store.SaveMessage(plain); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-keep-policy", TenantID: p.TenantID, UserID: p.UserID,
		BotID: inst.ID, SessionID: sess.ID, Title: "整理周报", Request: "帮我整理周报",
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	applyAt := time.Now().UTC().Add(8 * time.Minute).Truncate(time.Second)
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET status=?,wait_reason=?,open_question=?,answer_requirement=?,default_answer=?,default_apply_at=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitUserInput, "这次用哪个路径？", AnswerRequirementDefaultable, "继续用 InferX", applyAt.Unix(), c.ID); err != nil {
		t.Fatalf("seed policy: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_keep", CommitmentID: c.ID, RunID: "run_keep", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{ID: "run_keep", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, AssistantMessageID: plain.ID, Status: RunStatusPaused}
	svc.syncCommitmentOpenQuestion(store, lease, run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.OpenQuestion != "这次用哪个路径？" {
		t.Fatalf("open question = %q, want the still-open one", got.OpenQuestion)
	}
	if got.AnswerRequirement != AnswerRequirementDefaultable || got.DefaultAnswer != "继续用 InferX" || got.DefaultApplyAt.Unix() != applyAt.Unix() {
		t.Fatalf("policy = (%q,%q,%v), want the existing default kept", got.AnswerRequirement, got.DefaultAnswer, got.DefaultApplyAt)
	}
}

func TestUnsafeQuestionNeverGetsADefault(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	question := "现在发布，还是先存草稿？"
	assistant := Message{
		ID:         "msg_unsafe_ask",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    question,
		Metadata: map[string]string{
			metaAskUserQuestion:       question,
			metaAskUserInputType:      "choice",
			metaAskUserOptionsJSON:    "[" + strconv.Quote("现在发布") + "," + strconv.Quote("先存草稿") + "]",
			metaAskUserRequirement:    AnswerRequirementDefaultable,
			metaAskUserDefaultAnswer:  "先存草稿",
			metaAskUserAskedAt:        strconv.FormatInt(time.Now().UTC().Unix(), 10),
			metaAskUserDefaultApplyAt: strconv.FormatInt(time.Now().UTC().Add(10*time.Minute).Unix(), 10),
		},
	}
	if err := store.SaveMessage(assistant); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-unsafe-policy",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "发布周报",
		Request:   "把周报发布出去",
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET status=?,wait_reason=? WHERE id=?", CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatalf("park: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_unsafe", CommitmentID: c.ID, RunID: "run_unsafe", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{ID: "run_unsafe", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, AssistantMessageID: assistant.ID, Status: RunStatusPaused}
	svc.syncCommitmentOpenQuestion(store, lease, run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.AnswerRequirement != AnswerRequirementRequired || got.DefaultAnswer != "" || !got.DefaultApplyAt.IsZero() {
		t.Fatalf("publishing question kept a default: (%q,%q,%v)", got.AnswerRequirement, got.DefaultAnswer, got.DefaultApplyAt)
	}
	if svc.ensureDefaultAnswerWakeup(ctx, store, got) {
		t.Fatal("a required wait must not plan a default-answer wakeup")
	}
	var wakeups int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason=?", c.ID, CommitmentAnswerDefaultReason).Scan(&wakeups); err != nil {
		t.Fatalf("count wakeups: %v", err)
	}
	if wakeups != 0 {
		t.Fatalf("default wakeups = %d, want 0", wakeups)
	}
	snapshot, err := store.CommitmentMetricsSnapshot(ctx)
	if err != nil {
		t.Fatalf("CommitmentMetricsSnapshot: %v", err)
	}
	if snapshot.DefaultableQuestionsOfferedTotal != 0 || snapshot.DefaultAnswersAppliedTotal != 0 {
		t.Fatalf("unsafe question metrics = %+v, want no defaultable event", snapshot)
	}
}

func TestDefaultAnswerRechecksSafetyBeforeItApplies(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-unsafe-apply",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "发邮件",
		Request:   "把这份周报发出去",
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET status=?,wait_reason=?,open_question=?,answer_requirement=?,default_answer=?,default_apply_at=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitUserInput, "现在发送邮件吗？", AnswerRequirementDefaultable, "先发送", time.Now().UTC().Add(-5*time.Minute).Unix(), c.ID); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	wakePayload := `{"default_answer":"先发送","requirement":"defaultable","apply_at":"` + strconv.FormatInt(got.DefaultApplyAt.Unix(), 10) + `"}`
	if err := svc.executeDefaultAnswerWakeup(ctx, store, got, Wakeup{ID: "wk_unsafe", Payload: wakePayload}); err != nil {
		t.Fatalf("executeDefaultAnswerWakeup: %v", err)
	}
	after, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment after: %v", err)
	}
	if after.Status != CommitmentStatusWaiting || after.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("unsafe default moved the commitment to (%q,%q)", after.Status, after.WaitReason)
	}
	if after.AnswerRequirement != AnswerRequirementRequired || after.DefaultAnswer != "" {
		t.Fatalf("unsafe default stayed on the commitment: (%q,%q)", after.AnswerRequirement, after.DefaultAnswer)
	}
	var skipped, applied int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=?", c.ID, commitmentEventAnswerDefaultSkipped).Scan(&skipped); err != nil {
		t.Fatalf("count skipped events: %v", err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=?", c.ID, commitmentEventAnswerDefaultApplied).Scan(&applied); err != nil {
		t.Fatalf("count applied events: %v", err)
	}
	if skipped != 1 || applied != 0 {
		t.Fatalf("skipped=%d applied=%d, want 1/0", skipped, applied)
	}
	snapshot, err := store.CommitmentMetricsSnapshot(ctx)
	if err != nil {
		t.Fatalf("CommitmentMetricsSnapshot: %v", err)
	}
	if snapshot.DefaultAnswersSkippedTotal != 1 || snapshot.DefaultAnswersAppliedTotal != 0 || snapshot.DefaultAnswerAppliedRate != 0 {
		t.Fatalf("unsafe apply metrics = %+v, want 1 skipped / 0 applied / rate 0", snapshot)
	}
}

func TestDefaultAnswerSafetyReadsTheSessionQuestionWhenOpenQuestionIsEmpty(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, "bot_default_question", "msg-default-question", "发送周报", "现在发送邮件吗？", []string{"先发送", "取消"})
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET open_question='',answer_requirement=?,default_answer=?,default_apply_at=? WHERE id=?",
		AnswerRequirementDefaultable, "先发送", time.Now().UTC().Add(5*time.Minute).Unix(), c.ID); err != nil {
		t.Fatalf("seed default: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.OpenQuestion != "" {
		t.Fatalf("open question = %q, want empty for the fallback case", got.OpenQuestion)
	}
	if svc.defaultAnswerStillSafe(ctx, store, got, "先发送") {
		t.Fatal("the session ask's unsafe question must still reject the default when OpenQuestion is empty")
	}
}

func TestDefaultAnswerAppliedRateIsClampedToOne(t *testing.T) {
	ctx, store, _, p, inst, sess := notificationDelivererTestService(t)
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-rate-clamp",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "整理周报",
		Request:   "帮我整理周报",
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	if err := store.AppendCommitmentEvent(ctx, c.ID, commitmentEventAnswerDefaultOffered, "test", `{}`); err != nil {
		t.Fatalf("append offered: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := store.AppendCommitmentEvent(ctx, c.ID, commitmentEventAnswerDefaultApplied, "test", `{}`); err != nil {
			t.Fatalf("append applied: %v", err)
		}
	}
	snapshot, err := store.CommitmentMetricsSnapshot(ctx)
	if err != nil {
		t.Fatalf("CommitmentMetricsSnapshot: %v", err)
	}
	if snapshot.DefaultableQuestionsOfferedTotal != 1 || snapshot.DefaultAnswersAppliedTotal != 2 {
		t.Fatalf("metrics = %+v, want 1 offered and 2 applied", snapshot)
	}
	if snapshot.DefaultAnswerAppliedRate != 1 {
		t.Fatalf("applied rate = %v, want it clamped at 1", snapshot.DefaultAnswerAppliedRate)
	}
}

func TestDesktopBusyCommitmentParksOnSelfCheckAndFallsBack(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	const busyQuestion = "你正在用这个桌面，等你交还了我再接着做。"
	if err := store.SaveMessage(Message{
		ID:         "msg_busy_ask",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    busyQuestion,
		Metadata: map[string]string{
			metaAskUserQuestion:  busyQuestion,
			metaAskUserInputType: "text",
		},
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_busy", CommitmentID: c.ID, RunID: "run_busy", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:                 "run_busy",
		TenantID:           p.TenantID,
		UserID:             p.UserID,
		InstanceID:         inst.ID,
		SessionID:          sess.ID,
		AssistantMessageID: "msg_busy_ask",
		Status:             RunStatusPaused,
		Metadata:           map[string]string{TaskOutcomeKey: TaskOutcomeBlocked},
	}
	svc.parkMachineConditionCommitment(store, lease, run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.WaitReason != CommitmentWaitRecheck {
		t.Fatalf("wait reason = %q, want recheck for a desktop-busy wait", got.WaitReason)
	}
	var payloadRaw string
	if err := store.db.QueryRowContext(ctx, "SELECT payload_json FROM wakeups WHERE commitment_id=? AND reason=? ORDER BY rowid DESC LIMIT 1", c.ID, CommitmentBlockerRecheckReason).Scan(&payloadRaw); err != nil {
		t.Fatalf("desktop recheck wakeup missing: %v", err)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatalf("decode wakeup payload: %v", err)
	}
	if payload["condition_kind"] != CommitmentConditionDesktopBusy {
		t.Fatalf("condition_kind = %q, want %q", payload["condition_kind"], CommitmentConditionDesktopBusy)
	}
	for attempt := 2; attempt <= CommitmentDesktopBusyMaxAttempts; attempt++ {
		gotAttempt, planned, err := svc.ScheduleDesktopBusyCheck(ctx, c.ID, "person_busy", inst.ID)
		if err != nil || !planned || gotAttempt != attempt {
			t.Fatalf("attempt %d: planned=%v err=%v", gotAttempt, planned, err)
		}
	}
	attempt, planned, err := svc.ScheduleDesktopBusyCheck(ctx, c.ID, "person_busy", inst.ID)
	if err != nil {
		t.Fatalf("exhausted ScheduleDesktopBusyCheck: %v", err)
	}
	if planned || attempt != CommitmentDesktopBusyMaxAttempts+1 {
		t.Fatalf("exhausted check: attempt=%d planned=%v, want %d/false", attempt, planned, CommitmentDesktopBusyMaxAttempts+1)
	}
	if err := svc.FallbackCommitmentToPerson(ctx, c.ID, CommitmentDesktopBusyFallbackAsk); err != nil {
		t.Fatalf("FallbackCommitmentToPerson: %v", err)
	}
	after, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment after fallback: %v", err)
	}
	if after.WaitReason != CommitmentWaitUserInput || after.AnswerRequirement != AnswerRequirementRequired {
		t.Fatalf("fallback = (%q,%q), want a required person wait", after.WaitReason, after.AnswerRequirement)
	}
	if !strings.Contains(after.OpenQuestion, "用完了桌面") {
		t.Fatalf("fallback question = %q, want the resume hint", after.OpenQuestion)
	}
}

func TestDesktopBusyWaitResumesNowWhenThePersonAsks(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	const busyQuestion = "你正在用这个桌面，等你交还了我再接着做。"
	if err := store.SaveMessage(Message{
		ID:         "msg_busy_now",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    busyQuestion,
		Metadata: map[string]string{
			metaAskUserQuestion:  busyQuestion,
			metaAskUserInputType: "text",
		},
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_busy_now", CommitmentID: c.ID, RunID: "run_busy_now", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:                 "run_busy_now",
		TenantID:           p.TenantID,
		UserID:             p.UserID,
		InstanceID:         inst.ID,
		SessionID:          sess.ID,
		AssistantMessageID: "msg_busy_now",
		Status:             RunStatusPaused,
		Metadata:           map[string]string{TaskOutcomeKey: TaskOutcomeBlocked},
	}
	svc.parkMachineConditionCommitment(store, lease, run)

	state, err := svc.ResumeCommitment(ctx, p, c.ID)
	if err != nil {
		t.Fatalf("ResumeCommitment: %v", err)
	}
	if state == nil || state.Outcome != "resumed" {
		t.Fatalf("resume state = %#v, want resumed", state)
	}
	var recoveryPayload string
	if err := store.db.QueryRowContext(ctx, "SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='recovery_started' ORDER BY rowid DESC LIMIT 1", c.ID).Scan(&recoveryPayload); err != nil {
		t.Fatalf("recovery event missing: %v", err)
	}
	if !strings.Contains(recoveryPayload, "condition_cleared") {
		t.Fatalf("recovery event = %q, want condition_cleared", recoveryPayload)
	}
}

func TestWaitingReminderListsOptionsDefaultAndRhythm(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	applyAt := time.Now().UTC().Add(8 * time.Minute).Truncate(time.Second)
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, "bot_remind", "msg-remind-park", "整理周报", "这次用哪个路径？", []string{"继续用 InferX", "先观察"})
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET priority=?, open_question=?, answer_requirement=?, default_answer=?, default_apply_at=?, updated_at=? WHERE id=?",
		5, "这次用哪个路径？", AnswerRequirementDefaultable, "继续用 InferX", applyAt.Unix(), time.Now().UTC().Unix(), c.ID); err != nil {
		t.Fatalf("seed reminder: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if err := svc.executeUserInputReminder(ctx, store, got, Wakeup{ID: "wk_remind"}); err != nil {
		t.Fatalf("executeUserInputReminder: %v", err)
	}
	var body, payloadRaw string
	if err := store.db.QueryRowContext(ctx, "SELECT body, payload_json FROM notification_outbox WHERE id=?", "notice:remind:"+c.ID+":wk_remind").Scan(&body, &payloadRaw); err != nil {
		t.Fatalf("reminder outbox missing: %v", err)
	}
	if !strings.Contains(body, "可回复的选项：A. 继续用 InferX / B. 先观察") {
		t.Fatalf("reminder body = %q, want the replyable options", body)
	}
	if !strings.Contains(body, "按默认「继续用 InferX」继续") {
		t.Fatalf("reminder body = %q, want the default note", body)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatalf("decode reminder payload: %v", err)
	}
	for _, key := range []string{"commitment_id", "session_id", "bot_id", "timeout_sec"} {
		if _, ok := payload[key]; !ok {
			t.Errorf("reminder payload missing %q: %#v", key, payload)
		}
	}
	if payload["commitment_id"] != c.ID || payload["session_id"] != sess.ID || payload["bot_id"] != "bot_remind" {
		t.Fatalf("reminder payload ids = %#v", payload)
	}
	if timeout, ok := payload["timeout_sec"].(float64); !ok || int64(timeout) != int64(commitmentWaitingCloseAfter/time.Second) {
		t.Fatalf("reminder timeout_sec = %v, want %v", payload["timeout_sec"], int64(commitmentWaitingCloseAfter/time.Second))
	}
	var wakeAt int64
	if err := store.db.QueryRowContext(ctx, "SELECT wake_at FROM wakeups WHERE commitment_id=? AND reason='user_input_reminder' ORDER BY rowid DESC LIMIT 1", c.ID).Scan(&wakeAt); err != nil {
		t.Fatalf("next reminder wakeup missing: %v", err)
	}
	next := time.Unix(wakeAt, 0).UTC()
	want := time.Now().UTC().Add(6 * time.Hour)
	if d := next.Sub(want); d < -3*time.Minute || d > 3*time.Minute {
		t.Fatalf("next reminder at %v, want about 6h from now (%v)", next, want)
	}
}

func TestManualReviewBlockerReminderOmitsStaleSessionOptions(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	// Seed a commitment whose session previously had an ask_user with options,
	// then later paused for manual_review due to a rate-limit error (OpenQuestion == "").
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, "bot_manual", "msg-manual-park", "核查表格", "按哪一列算更新？", []string{"按更新时间列", "对比整表"})
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET wait_reason=?, blocker=?, open_question='', updated_at=? WHERE id=?",
		CommitmentWaitManualReview, "429 rate_limit exceeded", time.Now().UTC().Unix(), c.ID); err != nil {
		t.Fatalf("seed manual_review commitment: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if err := svc.executeUserInputReminder(ctx, store, got, Wakeup{ID: "wk_manual_remind"}); err != nil {
		t.Fatalf("executeUserInputReminder: %v", err)
	}
	var body string
	if err := store.db.QueryRowContext(ctx, "SELECT body FROM notification_outbox WHERE id=?", "notice:remind:"+c.ID+":wk_manual_remind").Scan(&body); err != nil {
		t.Fatalf("reminder outbox missing: %v", err)
	}
	if !strings.Contains(body, "模型接口触发限流或额度不足") {
		t.Fatalf("reminder body = %q, want humanized rate-limit blocker", body)
	}
	if strings.Contains(body, "可回复的选项") || strings.Contains(body, "按更新时间列") || strings.Contains(body, "对比整表") {
		t.Fatalf("reminder body leaked stale session options onto manual_review blocker: %q", body)
	}
}

func TestWaitingReminderPolicyRespectsRequirement(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	optional := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, "bot_remind_opt", "msg-remind-opt", "整理周报", "这次用哪个路径？", []string{"继续用 InferX", "先观察"})
	if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET answer_requirement=? WHERE id=?", AnswerRequirementOptional, optional.ID); err != nil {
		t.Fatalf("seed optional: %v", err)
	}
	gotOptional, err := store.GetCommitment(ctx, optional.ID)
	if err != nil {
		t.Fatalf("GetCommitment optional: %v", err)
	}
	if svc.ensureWaitingCommitmentReminder(ctx, store, gotOptional, time.Hour) {
		t.Fatal("an optional notice must not schedule a reminder")
	}
	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason='user_input_reminder'", optional.ID).Scan(&count); err != nil {
		t.Fatalf("count optional reminders: %v", err)
	}
	if count != 0 {
		t.Fatalf("optional reminder wakeups = %d, want 0", count)
	}
}

func TestDefaultableReminderFiresBeforeTheDeadline(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	applyAt := time.Now().UTC().Add(5 * time.Minute).Truncate(time.Second)
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, "bot_remind_default", "msg-remind-default", "整理周报", "这次用哪个路径？", []string{"继续用 InferX", "先观察"})
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET answer_requirement=?, default_answer=?, default_apply_at=? WHERE id=?",
		AnswerRequirementDefaultable, "继续用 InferX", applyAt.Unix(), c.ID); err != nil {
		t.Fatalf("seed defaultable: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if !svc.ensureWaitingCommitmentReminder(ctx, store, got, time.Hour) {
		t.Fatal("a defaultable wait must schedule its reminder")
	}
	var wakeAt int64
	if err := store.db.QueryRowContext(ctx, "SELECT wake_at FROM wakeups WHERE commitment_id=? AND reason='user_input_reminder' ORDER BY rowid DESC LIMIT 1", c.ID).Scan(&wakeAt); err != nil {
		t.Fatalf("reminder wakeup missing: %v", err)
	}
	next := time.Unix(wakeAt, 0).UTC()
	want := applyAt.Add(-time.Minute)
	if d := next.Sub(want); d < -30*time.Second || d > 30*time.Second {
		t.Fatalf("reminder at %v, want about one minute before the default deadline %v", next, want)
	}
}

func TestConditionWaitNoticeIsQueuedOnce(t *testing.T) {
	ctx := context.Background()
	store, svc, p, _, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	svc.queueConditionWaitNotice(ctx, store, got, CommitmentConditionDesktopBusy)
	svc.queueConditionWaitNotice(ctx, store, got, CommitmentConditionDesktopBusy)
	var count int
	var payloadRaw string
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1), MAX(payload_json) FROM notification_outbox WHERE id=?", "notice:condition-wait:"+c.ID+":"+CommitmentConditionDesktopBusy).Scan(&count, &payloadRaw); err != nil {
		t.Fatalf("condition notice query: %v", err)
	}
	if count != 1 {
		t.Fatalf("condition notices = %d, want 1 under the stable outbox id", count)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatalf("decode condition notice: %v", err)
	}
	if payload["condition_kind"] != CommitmentConditionDesktopBusy {
		t.Fatalf("condition_kind = %q, want %q", payload["condition_kind"], CommitmentConditionDesktopBusy)
	}
}

func TestParkConditionWaitSkipsBoilerplateNoticeWhenRunAlreadyReplied(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)
	epoch, err := store.BeginExecution(ctx, c.ID, "run_visible_reply", "maclawsrv", "worker-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_visible", CommitmentID: c.ID, RunID: "run_visible_reply", ExecutionEpoch: epoch, WorkerType: "maclawsrv"}
	if err := store.SetCommitmentWait(ctx, c.ID, lease.ExecutionEpoch, CommitmentWaitUserInput, "waiting", "测试机掉线"); err != nil {
		t.Fatalf("SetCommitmentWait: %v", err)
	}
	msg := Message{
		ID:         "msg_asst_visible",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       "assistant",
		Content:    "安装包已构建好，但测试机掉线，我安排了每 10 分钟检查一次，恢复后自动重装。",
	}
	if err := store.SaveMessage(msg); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	run := &Run{
		ID:                 "run_visible_reply",
		TenantID:           p.TenantID,
		UserID:             p.UserID,
		InstanceID:         inst.ID,
		SessionID:          sess.ID,
		AssistantMessageID: msg.ID,
		Status:             RunStatusSucceeded,
		Metadata: map[string]string{
			"outcome_blocker":          "person_machine",
			CommitmentMachineTargetKey: "172.17.0.2:5555",
		},
	}
	svc.parkMachineConditionCommitment(store, lease, run)

	after, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if after.Status != CommitmentStatusWaiting || after.WaitReason != CommitmentWaitRecheck {
		t.Fatalf("commitment state = %s/%s, want waiting/recheck", after.Status, after.WaitReason)
	}
	var count int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM notification_outbox WHERE id=?", "notice:condition-wait:"+c.ID+":"+CommitmentConditionMachine).Scan(&count); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if count != 0 {
		t.Fatalf("redundant condition wait notice queued %d times, want 0 when run already replied", count)
	}
}

func TestShadowAttachContinuationRunMatchesOutcomeParent(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)
	epoch, err := store.BeginExecution(ctx, c.ID, "run_parent_1", "maclawsrv", "worker-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("BeginExecution parent: %v", err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run_parent_1")
	if err != nil {
		t.Fatalf("ActiveLeaseForRun parent: %v", err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomeDone, ""); err != nil {
		t.Fatalf("FinishExecutionLease parent: %v", err)
	}
	child := Run{
		ID:         "run_child_continue",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Metadata: map[string]string{
			"outcome_parent": "run_parent_1",
			"control_input":  "true",
			"bot_task":       "自动继续上一步",
		},
	}
	if attached := svc.shadowAttachCommitmentForContinuationRun(ctx, child.Metadata, child); !attached {
		t.Fatalf("expected outcome_parent continuation run to attach to parent commitment")
	}
	got, err := store.CommitmentForRun(ctx, child.ID)
	if err != nil {
		t.Fatalf("CommitmentForRun(child): %v", err)
	}
	if got.ID != c.ID {
		t.Fatalf("child commitment = %s, want parent %s", got.ID, c.ID)
	}
}

func TestCommitmentNotificationTextUsesOutcomeResultsAndSuppressesZeroInfoWaitingFiller(t *testing.T) {
	store, _, p, inst, sess := newMachineWaitFixture(t)
	msgWithOutcome := Message{
		ID:         "msg_outcome_only",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       "assistant",
		Content:    "",
		Metadata: map[string]string{
			"send_to_user":    "",
			"outcome_results": "APK 已构建完成，但测试机仍离线，已挂每 10 分钟检查。",
		},
	}
	if err := store.SaveMessage(msgWithOutcome); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	c := Commitment{Status: CommitmentStatusWaiting, WaitReason: CommitmentWaitUserInput}
	run := &Run{SessionID: sess.ID, AssistantMessageID: msgWithOutcome.ID}
	if got := commitmentNotificationText(store, c, run); got != "APK 已构建完成，但测试机仍离线，已挂每 10 分钟检查。" {
		t.Fatalf("got %q, want outcome_results text", got)
	}

	// When there is no assistant text, no outcome_results, and no OpenQuestion,
	// waiting_user_input and manual_review must return empty instead of zero-info filler.
	emptyRun := &Run{SessionID: sess.ID}
	if got := commitmentNotificationText(store, c, emptyRun); got != "" {
		t.Fatalf("empty waiting_user_input got %q, want empty", got)
	}
	manual := Commitment{Status: CommitmentStatusWaiting, WaitReason: CommitmentWaitManualReview}
	if got := commitmentNotificationText(store, manual, emptyRun); got != "" {
		t.Fatalf("empty manual_review got %q, want empty", got)
	}
}

func TestRunHasVisibleAssistantReplyHandlesSilentTokenAndSendToUser(t *testing.T) {
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	silentMsg := Message{
		ID:         "msg_silent_token",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       "assistant",
		Content:    "NO_UPDATE",
	}
	if err := store.SaveMessage(silentMsg); err != nil {
		t.Fatalf("SaveMessage silent: %v", err)
	}
	if svc.runHasVisibleAssistantReply(&Run{SessionID: sess.ID, AssistantMessageID: silentMsg.ID}) {
		t.Fatalf("NO_UPDATE message must not count as a visible reply")
	}

	sendOnlyMsg := Message{
		ID:         "msg_send_only",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       "assistant",
		Content:    "",
		Metadata:   map[string]string{"send_to_user": "测试机已离线，稍后自动复查。"},
	}
	if err := store.SaveMessage(sendOnlyMsg); err != nil {
		t.Fatalf("SaveMessage send_only: %v", err)
	}
	if !svc.runHasVisibleAssistantReply(&Run{SessionID: sess.ID, AssistantMessageID: sendOnlyMsg.ID}) {
		t.Fatalf("non-empty send_to_user metadata must count as a visible reply")
	}
}

func TestSyncCommitmentOpenQuestionSuppliesActionablePromptForPartialWithoutAsk(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)
	epoch, err := store.BeginExecution(ctx, c.ID, "run_partial_no_ask", "maclawsrv", "worker-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_partial", CommitmentID: c.ID, RunID: "run_partial_no_ask", ExecutionEpoch: epoch, WorkerType: "maclawsrv"}
	if err := store.SetCommitmentWait(ctx, c.ID, epoch, CommitmentWaitUserInput, "waiting for your answer", ""); err != nil {
		t.Fatalf("SetCommitmentWait: %v", err)
	}
	msg := Message{
		ID:         "msg_plain_report",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       "assistant",
		Content:    "已发布《Uspace 解读》链接：https://blog.csdn.net/znsoft/article/details/173235336",
	}
	if err := store.SaveMessage(msg); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}
	run := &Run{
		ID:                 "run_partial_no_ask",
		TenantID:           p.TenantID,
		UserID:             p.UserID,
		InstanceID:         inst.ID,
		SessionID:          sess.ID,
		AssistantMessageID: msg.ID,
		Status:             RunStatusPaused,
		Metadata:           map[string]string{TaskOutcomeKey: TaskOutcomePartial},
	}
	svc.syncCommitmentOpenQuestion(store, lease, run)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if strings.TrimSpace(got.OpenQuestion) == "" {
		t.Fatalf("expected actionable prompt for partial waiting/user_input without explicit ask, got empty")
	}
	if !strings.Contains(got.OpenQuestion, "「"+c.Title+"」") {
		t.Fatalf("expected actionable prompt to name the task title %q, got %q", c.Title, got.OpenQuestion)
	}
}

func TestQualifyGenericCommitmentPromptNamesLegacyTask(t *testing.T) {
	c := Commitment{Title: "diamond-dream-v1.0.1-release"}
	got := qualifyGenericCommitmentPrompt(c, legacyOutcomePromptUnverified)
	want := "「diamond-dream-v1.0.1-release」的结果还没完全核实，需要我再检查一遍，还是这样就可以了？"
	if got != want {
		t.Fatalf("qualifyGenericCommitmentPrompt = %q, want %q", got, want)
	}
	if same := qualifyGenericCommitmentPrompt(c, "现在推送吗？"); same != "现在推送吗？" {
		t.Fatalf("explicit question must remain untouched, got %q", same)
	}
}

func TestScheduleCommitmentPartialReturnsToTimerAndHealsStaleWait(t *testing.T) {
	store, svc, p, _, sess := newMachineWaitFixture(t)
	ctx := context.Background()
	schedID := ScheduleCommitmentID("sched-daily-paper")
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		ID:        schedID,
		MessageID: ScheduleCommitmentMessageID("sched-daily-paper"),
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_paper",
		SessionID: sess.ID,
		Title:     "daily-paper-publish",
		Request:   "每天 8 点发布热门论文",
	})
	if err != nil {
		t.Fatalf("CreateCommitmentIdempotent: %v", err)
	}
	epoch, err := store.BeginExecution(ctx, c.ID, "run_sched_partial", "maclawsrv", "w1", time.Minute)
	if err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run_sched_partial")
	if err != nil {
		t.Fatalf("ActiveLeaseForRun: %v", err)
	}
	if err := store.FinishExecutionLeaseWithVerificationInput(ctx, lease.LeaseID, epoch, string(RunStatusSucceeded), TaskOutcomePartial, "", CommitmentVerificationInput{}); err != nil {
		t.Fatalf("FinishExecutionLeaseWithVerificationInput: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitTimer {
		t.Fatalf("schedule partial round got status=%s wait=%s, want waiting/timer", got.Status, got.WaitReason)
	}

	// Explicit awaiting_user on a schedule commitment still pauses in user_input.
	epoch2, err := store.BeginExecution(ctx, c.ID, "run_sched_ask", "maclawsrv", "w1", time.Minute)
	if err != nil {
		t.Fatalf("BeginExecution 2: %v", err)
	}
	lease2, err := store.ActiveLeaseForRun(ctx, "run_sched_ask")
	if err != nil {
		t.Fatalf("ActiveLeaseForRun 2: %v", err)
	}
	if err := store.FinishExecutionLeaseWithVerificationInput(ctx, lease2.LeaseID, epoch2, string(RunStatusPaused), TaskOutcomeAwaitingUser, "", CommitmentVerificationInput{}); err != nil {
		t.Fatalf("FinishExecutionLeaseWithVerificationInput 2: %v", err)
	}
	got2, _ := store.GetCommitment(ctx, c.ID)
	if got2.Status != CommitmentStatusWaiting || got2.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("schedule awaiting_user got status=%s wait=%s, want waiting/user_input", got2.Status, got2.WaitReason)
	}

	// Legacy stuck schedule commitment with generic verification question heals back to timer.
	if err := store.SetCommitmentOpenQuestion(ctx, c.ID, got2.ExecutionEpoch, legacyOutcomePromptUnverified); err != nil {
		t.Fatalf("SetCommitmentOpenQuestion: %v", err)
	}
	if !svc.HealStaleScheduleCommitmentWait(ctx, c.ID) {
		t.Fatal("expected HealStaleScheduleCommitmentWait to heal legacy generic user_input wait")
	}
	healed, _ := store.GetCommitment(ctx, c.ID)
	if healed.Status != CommitmentStatusWaiting || healed.WaitReason != CommitmentWaitTimer || healed.OpenQuestion != "" {
		t.Fatalf("healed commitment unexpected: status=%s wait=%s q=%q", healed.Status, healed.WaitReason, healed.OpenQuestion)
	}

	// Returning a schedule commitment to timer wait must also clear any stale open_question.
	epoch3, err := store.BeginExecution(ctx, c.ID, "run_sched_clear_q", "maclawsrv", "w1", time.Minute)
	if err != nil {
		t.Fatalf("BeginExecution 3: %v", err)
	}
	if err := store.SetCommitmentOpenQuestion(ctx, c.ID, epoch3, "旧问题"); err != nil {
		t.Fatalf("SetCommitmentOpenQuestion 3: %v", err)
	}
	lease3, err := store.ActiveLeaseForRun(ctx, "run_sched_clear_q")
	if err != nil {
		t.Fatalf("ActiveLeaseForRun 3: %v", err)
	}
	if err := store.FinishExecutionLeaseWithVerificationInput(ctx, lease3.LeaseID, epoch3, string(RunStatusSucceeded), TaskOutcomeUnverified, "", CommitmentVerificationInput{}); err != nil {
		t.Fatalf("FinishExecutionLeaseWithVerificationInput 3: %v", err)
	}
	got3, _ := store.GetCommitment(ctx, c.ID)
	if got3.Status != CommitmentStatusWaiting || got3.WaitReason != CommitmentWaitTimer || got3.OpenQuestion != "" {
		t.Fatalf("schedule timer wait retained stale open_question: status=%s wait=%s q=%q", got3.Status, got3.WaitReason, got3.OpenQuestion)
	}
}

func TestResolveCommitmentTitleInheritsBusinessTitleOverControlLabel(t *testing.T) {
	store, _, p, _, sess := newMachineWaitFixture(t)
	ctx := context.Background()
	parent, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg_parent_biz",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_1",
		SessionID: sess.ID,
		Title:     "给钻石迷情打 v1.0.1 安装包",
		Request:   "给钻石迷情打 v1.0.1 安装包",
	})
	if err != nil {
		t.Fatalf("CreateCommitmentIdempotent: %v", err)
	}

	// 1. Explicit commitment_title takes highest priority.
	got1 := resolveCommitmentTitleForRun(ctx, store, p, sess.ID, map[string]string{
		"control_input":    "true",
		"commitment_title": "发布 angrybird v1.0.4",
	}, Run{Metadata: map[string]string{botTaskMetaKey: "自动继续上一步"}})
	if got1 != "发布 angrybird v1.0.4" {
		t.Fatalf("got1=%q, want explicit commitment_title", got1)
	}

	// 2. Without commitment_title, control_input inherits parent commitment Title.
	got2 := resolveCommitmentTitleForRun(ctx, store, p, sess.ID, map[string]string{
		"control_input": "true",
		"commitment_id": parent.ID,
	}, Run{Metadata: map[string]string{botTaskMetaKey: "自动继续上一步"}})
	if got2 != parent.Title {
		t.Fatalf("got2=%q, want parent title %q", got2, parent.Title)
	}

	// 3. Without commitment_id, control_input falls back to session's most recent non-control commitment Title.
	got3 := resolveCommitmentTitleForRun(ctx, store, p, sess.ID, map[string]string{
		"control_input": "true",
	}, Run{Metadata: map[string]string{botTaskMetaKey: "自动继续上一步"}})
	if got3 != parent.Title {
		t.Fatalf("got3=%q, want session title %q", got3, parent.Title)
	}
}
