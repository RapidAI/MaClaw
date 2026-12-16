package agentservice

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"
)

// seedDefaultTestWaitingCommitment parks a commitment on one defaultable
// question with the given deadline, the shape a parked run leaves behind.
func seedDefaultTestWaitingCommitment(t *testing.T, ctx context.Context, store *SQLiteStore, p Principal, inst *Instance, sess *Session, suffix, question, answer string, applyAt time.Time) Commitment {
	t.Helper()
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-default-wakeup-" + suffix,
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
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET status=?,wait_reason=?,open_question=?,answer_requirement=?,default_answer=?,default_apply_at=?,updated_at=? WHERE id=?",
		CommitmentStatusWaiting, CommitmentWaitUserInput, question, AnswerRequirementDefaultable, answer, applyAt.Unix(), time.Now().UTC().Unix(), c.ID); err != nil {
		t.Fatalf("seed defaultable wait: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	return got
}

func TestDefaultAnswerWakeupFollowsTheCurrentQuestionDeadline(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	t1 := time.Now().UTC().Add(8 * time.Minute).Truncate(time.Second)
	got := seedDefaultTestWaitingCommitment(t, ctx, store, p, inst, sess, "move", "这次用哪个路径？", "继续用 InferX", t1)
	if !svc.ensureDefaultAnswerWakeup(ctx, store, got) {
		t.Fatal("the first defaultable deadline must plan a wakeup")
	}
	if svc.ensureDefaultAnswerWakeup(ctx, store, got) {
		t.Fatal("re-planning the same deadline must not create a second wakeup")
	}
	var firstID, firstKey string
	if err := store.db.QueryRowContext(ctx, "SELECT id,fire_key FROM wakeups WHERE commitment_id=? AND reason=? AND status='pending'", got.ID, CommitmentAnswerDefaultReason).Scan(&firstID, &firstKey); err != nil {
		t.Fatalf("first default wakeup missing: %v", err)
	}
	if want := got.ID + ":default-answer:" + strconv.FormatInt(t1.Unix(), 10); firstKey != want {
		t.Fatalf("first fire key = %q, want %q", firstKey, want)
	}

	// The run asked a new question with its own default and deadline while
	// the old timer was still pending.
	t2 := t1.Add(5 * time.Minute)
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET open_question=?,answer_requirement=?,default_answer=?,default_apply_at=?,updated_at=? WHERE id=?",
		"用哪份数据？", AnswerRequirementDefaultable, "用上周的", t2.Unix(), time.Now().UTC().Unix(), got.ID); err != nil {
		t.Fatalf("replace question: %v", err)
	}
	got2, err := store.GetCommitment(ctx, got.ID)
	if err != nil {
		t.Fatalf("GetCommitment after replace: %v", err)
	}
	if !svc.ensureDefaultAnswerWakeup(ctx, store, got2) {
		t.Fatal("a new question deadline must plan its own default wakeup")
	}
	var oldStatus string
	if err := store.db.QueryRowContext(ctx, "SELECT status FROM wakeups WHERE id=?", firstID).Scan(&oldStatus); err != nil {
		t.Fatalf("read old wakeup: %v", err)
	}
	if oldStatus != "superseded" {
		t.Fatalf("stale default wakeup status = %q, want superseded", oldStatus)
	}
	rows, err := store.db.QueryContext(ctx, "SELECT id,fire_key,payload_json FROM wakeups WHERE commitment_id=? AND reason=? AND status IN ('pending','claimed')", got.ID, CommitmentAnswerDefaultReason)
	if err != nil {
		t.Fatalf("open default wakeups: %v", err)
	}
	defer rows.Close()
	type openWake struct{ id, key, payload string }
	var open []openWake
	for rows.Next() {
		var w openWake
		if err := rows.Scan(&w.id, &w.key, &w.payload); err != nil {
			t.Fatalf("scan open wakeup: %v", err)
		}
		open = append(open, w)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if len(open) != 1 {
		t.Fatalf("open default wakeups = %d, want only the current deadline (%#v)", len(open), open)
	}
	if want := got.ID + ":default-answer:" + strconv.FormatInt(t2.Unix(), 10); open[0].key != want {
		t.Fatalf("new fire key = %q, want %q", open[0].key, want)
	}
	var payload map[string]string
	if err := json.Unmarshal([]byte(open[0].payload), &payload); err != nil {
		t.Fatalf("decode new wakeup payload: %v", err)
	}
	if payload["default_answer"] != "用上周的" || payload["apply_at"] != strconv.FormatInt(t2.Unix(), 10) {
		t.Fatalf("new wakeup payload = %#v, want the new default and deadline", payload)
	}
}

func TestStaleDefaultAnswerWakeupDoesNotApplyEarly(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	t1 := time.Now().UTC().Add(8 * time.Minute).Truncate(time.Second)
	got := seedDefaultTestWaitingCommitment(t, ctx, store, p, inst, sess, "stale", "这次用哪个路径？", "继续用 InferX", t1)
	if !svc.ensureDefaultAnswerWakeup(ctx, store, got) {
		t.Fatal("plan default wakeup")
	}
	var oldWakeID, oldPayload string
	if err := store.db.QueryRowContext(ctx, "SELECT id,payload_json FROM wakeups WHERE commitment_id=? AND reason=? AND status='pending'", got.ID, CommitmentAnswerDefaultReason).Scan(&oldWakeID, &oldPayload); err != nil {
		t.Fatalf("read old wakeup: %v", err)
	}
	t2 := time.Now().UTC().Add(13 * time.Minute).Truncate(time.Second)
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET open_question=?,answer_requirement=?,default_answer=?,default_apply_at=?,updated_at=? WHERE id=?",
		"用哪份数据？", AnswerRequirementDefaultable, "用上周的", t2.Unix(), time.Now().UTC().Unix(), got.ID); err != nil {
		t.Fatalf("replace question: %v", err)
	}
	current, err := store.GetCommitment(ctx, got.ID)
	if err != nil {
		t.Fatalf("GetCommitment after replace: %v", err)
	}

	// The old deadline fires after the question moved on: it must neither
	// apply the new default early nor claim the new default as its own.
	if err := svc.executeDefaultAnswerWakeup(ctx, store, current, Wakeup{ID: oldWakeID, Payload: oldPayload}); err != nil {
		t.Fatalf("execute stale default wakeup: %v", err)
	}
	// A timer that matches the new deadline but fires before it is not
	// allowed to apply early either.
	early := `{"default_answer":"用上周的","requirement":"defaultable","apply_at":"` + strconv.FormatInt(t2.Unix(), 10) + `"}`
	if err := svc.executeDefaultAnswerWakeup(ctx, store, current, Wakeup{ID: "wk_early", Payload: early}); err != nil {
		t.Fatalf("execute early default wakeup: %v", err)
	}
	after, err := store.GetCommitment(ctx, got.ID)
	if err != nil {
		t.Fatalf("GetCommitment after stale fires: %v", err)
	}
	if after.Status != CommitmentStatusWaiting || after.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("stale default wakeup moved the wait to (%q,%q)", after.Status, after.WaitReason)
	}
	if after.AnswerRequirement != AnswerRequirementDefaultable || after.DefaultAnswer != "用上周的" {
		t.Fatalf("current policy = (%q,%q), want the new question's default kept", after.AnswerRequirement, after.DefaultAnswer)
	}
	var applied, notices, answeredWakeups int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=?", got.ID, commitmentEventAnswerDefaultApplied).Scan(&applied); err != nil {
		t.Fatalf("count applied events: %v", err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM notification_outbox WHERE id=?", "notice:answer-default:"+got.ID).Scan(&notices); err != nil {
		t.Fatalf("count notices: %v", err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason='question_answered'", got.ID).Scan(&answeredWakeups); err != nil {
		t.Fatalf("count answer wakeups: %v", err)
	}
	if applied != 0 || notices != 0 || answeredWakeups != 0 {
		t.Fatalf("stale fires applied=%d notices=%d answered=%d, want all 0", applied, notices, answeredWakeups)
	}
	// The first stale fire re-planned the current deadline so it is not lost.
	var openKey string
	if err := store.db.QueryRowContext(ctx, "SELECT fire_key FROM wakeups WHERE commitment_id=? AND reason=? AND status='pending'", got.ID, CommitmentAnswerDefaultReason).Scan(&openKey); err != nil {
		t.Fatalf("re-planned default wakeup missing: %v", err)
	}
	if want := got.ID + ":default-answer:" + strconv.FormatInt(t2.Unix(), 10); openKey != want {
		t.Fatalf("re-planned fire key = %q, want %q", openKey, want)
	}
}

func TestDefaultAnswerDoesNotAnnounceAfterThePersonAnswered(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	deadline := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Second)
	got := seedDefaultTestWaitingCommitment(t, ctx, store, p, inst, sess, "answered", "这次用哪个路径？", "继续用 InferX", deadline)
	if !svc.ensureDefaultAnswerWakeup(ctx, store, got) {
		t.Fatal("plan default wakeup")
	}
	var wakeID, wakePayload string
	if err := store.db.QueryRowContext(ctx, "SELECT id,payload_json FROM wakeups WHERE commitment_id=? AND reason=? AND status='pending'", got.ID, CommitmentAnswerDefaultReason).Scan(&wakeID, &wakePayload); err != nil {
		t.Fatalf("read default wakeup: %v", err)
	}
	// The person answered first, ending the wait.
	ended, err := store.AnswerCommitmentQuestionWithTransition(ctx, got.ID, "msg-user-answered", "继续用 InferX")
	if err != nil {
		t.Fatalf("AnswerCommitmentQuestionWithTransition: %v", err)
	}
	if !ended {
		t.Fatal("the person's answer must end the waiting question")
	}
	// A worker that prefetched the old snapshot now runs the due default.
	if err := svc.executeDefaultAnswerWakeup(ctx, store, got, Wakeup{ID: wakeID, Payload: wakePayload}); err != nil {
		t.Fatalf("execute default wakeup after answer: %v", err)
	}
	// Even if the row were still waiting when the handler read it, the
	// source helper must report that no wait was ended instead of scheduling
	// a default answer wakeup.
	applied, err := svc.answerCommitmentQuestionWithSource(ctx, p, got.ID, "default:"+got.ID, "继续用 InferX", "default")
	if err != nil {
		t.Fatalf("answerCommitmentQuestionWithSource: %v", err)
	}
	if applied {
		t.Fatal("answering an already-answered wait must report applied=false")
	}
	var appliedEvents, notices, answerWakeups int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=?", got.ID, commitmentEventAnswerDefaultApplied).Scan(&appliedEvents); err != nil {
		t.Fatalf("count applied events: %v", err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM notification_outbox WHERE id=?", "notice:answer-default:"+got.ID).Scan(&notices); err != nil {
		t.Fatalf("count notices: %v", err)
	}
	var answerPayload string
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1), COALESCE(MAX(payload_json), '') FROM wakeups WHERE commitment_id=? AND reason='question_answered'", got.ID).Scan(&answerWakeups, &answerPayload); err != nil {
		t.Fatalf("count answer wakeups: %v", err)
	}
	if appliedEvents != 0 || notices != 0 || answerWakeups != 1 {
		t.Fatalf("after user answered: applied=%d notices=%d answer_wakeups=%d, want 0/0/1", appliedEvents, notices, answerWakeups)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(answerPayload), &payload); err != nil {
		t.Fatalf("decode answer wakeup payload %q: %v", answerPayload, err)
	}
	if source, _ := payload["answer_source"].(string); source != "user" {
		t.Fatalf("answer wakeup source = %q, want user", source)
	}
}

func TestDefaultAnswerUsesTheLiveDefaultAtTheSameDeadline(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	deadline := time.Now().UTC().Add(-1 * time.Minute).Truncate(time.Second)
	got := seedDefaultTestWaitingCommitment(t, ctx, store, p, inst, sess, "same-deadline", "这次用哪个路径？", "继续用 InferX", deadline)
	if !svc.ensureDefaultAnswerWakeup(ctx, store, got) {
		t.Fatal("plan default wakeup")
	}
	var wakeID, wakePayload string
	if err := store.db.QueryRowContext(ctx, "SELECT id,payload_json FROM wakeups WHERE commitment_id=? AND reason=? AND status='pending'", got.ID, CommitmentAnswerDefaultReason).Scan(&wakeID, &wakePayload); err != nil {
		t.Fatalf("read default wakeup: %v", err)
	}
	// The default changed while the deadline stayed the same. The deadline
	// already passed, so the due timer must apply the live default from the
	// row, not the older value frozen in the timer payload.
	if _, err := store.db.ExecContext(ctx,
		"UPDATE commitments SET open_question=?,answer_requirement=?,default_answer=?,default_apply_at=?,updated_at=? WHERE id=?",
		"用哪份数据？", AnswerRequirementDefaultable, "用上周的", deadline.Unix(), time.Now().UTC().Unix(), got.ID); err != nil {
		t.Fatalf("update default at same deadline: %v", err)
	}
	current, err := store.GetCommitment(ctx, got.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if err := svc.executeDefaultAnswerWakeup(ctx, store, current, Wakeup{ID: wakeID, Payload: wakePayload}); err != nil {
		t.Fatalf("execute default wakeup: %v", err)
	}
	after, err := store.GetCommitment(ctx, got.ID)
	if err != nil {
		t.Fatalf("GetCommitment after: %v", err)
	}
	if after.Status != CommitmentStatusInProgress || after.WaitReason != CommitmentWaitNone {
		t.Fatalf("status = (%q,%q), want the default to continue the duty", after.Status, after.WaitReason)
	}
	var appliedPayload string
	if err := store.db.QueryRowContext(ctx, "SELECT payload_json FROM wakeups WHERE commitment_id=? AND reason='question_answered' AND payload_json LIKE '%answer_source%'", got.ID).Scan(&appliedPayload); err != nil {
		t.Fatalf("answer wakeup missing: %v", err)
	}
	var answerPayload map[string]string
	if err := json.Unmarshal([]byte(appliedPayload), &answerPayload); err != nil {
		t.Fatalf("decode answer payload: %v", err)
	}
	if answerPayload["answer"] != "用上周的" || answerPayload["answer_source"] != "default" {
		t.Fatalf("answer payload = %#v, want the live default", answerPayload)
	}
}
