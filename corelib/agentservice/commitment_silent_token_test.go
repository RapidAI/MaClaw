package agentservice

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A watcher round answers a sweep with the machine token: nothing changed.
// The commitment notice is a separate channel and used to carry that word
// into the chat next to the verification notice (2026-12-07, Bot 9).
func TestCommitmentRunNotificationDropsTheSilentToken(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	silent := newSilentCommitment(t, ctx, store, p, inst, sess, "run-silent", "msg-silent-out", "NO_UPDATE")
	svc.queueCommitmentRunNotification(store, silent.lease, silent.run)
	var count int
	if err := store.db.QueryRow(`SELECT count(1) FROM notification_outbox WHERE body LIKE ?`, "%"+commitmentSilentToken+"%").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("the machine token reached the outbox %d time(s)", count)
	}
	var rows int
	if err := store.db.QueryRow(`SELECT count(1) FROM notification_outbox`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("a round that said nothing queued %d notice(s)", rows)
	}
}

// A round that reported something is still delivered. The token is dropped,
// not the notice.
func TestCommitmentRunNotificationKeepsARealReport(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	real := newSilentCommitment(t, ctx, store, p, inst, sess, "run-real", "msg-real-out", "APK 已经发给你了。")
	svc.queueCommitmentRunNotification(store, real.lease, real.run)
	var body string
	if err := store.db.QueryRow(`SELECT body FROM notification_outbox LIMIT 1`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "APK 已经发给你了。" {
		t.Fatalf("body = %q", body)
	}
}

// The notice keeps the sentence the person must read and drops the machine
// word that rode along with it.
func TestCommitmentNotificationBodyDropsTheTokenOnly(t *testing.T) {
	if body, keep := commitmentNotificationBody("NO_UPDATE"); keep || body != "" {
		t.Fatalf("body = %q keep = %v", body, keep)
	}
	body, keep := commitmentNotificationBody("这件还不能确认已经完成：系统没有拿到可核验的结果证据。\nNO_UPDATE")
	if !keep || body != "这件还不能确认已经完成：系统没有拿到可核验的结果证据。" {
		t.Fatalf("body = %q keep = %v", body, keep)
	}
	if !commitmentSilentMessage(&Message{Content: "NO_UPDATE"}) {
		t.Fatal("the silent round was not recognized")
	}
	if commitmentSilentMessage(&Message{Content: "APK 已经发给你了。"}) {
		t.Fatal("a real report was taken for a silent round")
	}
	// A body that carries a sentence next to the machine word is not a
	// silent round: the sentence keeps its verification notice.
	if commitmentSilentMessage(&Message{Content: "NO_UPDATE\nAPK 已经发给你了。"}) {
		t.Fatal("a body with a sentence was taken for a silent round")
	}
	body, keep = commitmentNotificationBody("NO_UPDATE\nAPK 已经发给你了。")
	if !keep || body != "APK 已经发给你了。" {
		t.Fatalf("body = %q keep = %v", body, keep)
	}
	for _, raw := range []string{"`NO_UPDATE`", "**NO_UPDATE**", "NO_UPDATE。", "NO_UPDATE.", "“NO_UPDATE”"} {
		if !commitmentNotificationIsSilent(raw) {
			t.Fatalf("expected %q to be treated as silent", raw)
		}
		if b, k := commitmentNotificationBody(raw); k || b != "" {
			t.Fatalf("expected %q dropped, got body=%q keep=%v", raw, b, k)
		}
	}
}

func TestSilencedScheduleRunDoesNotQueueGenericWaitingNotice(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	silent := newSilentCommitment(t, ctx, store, p, inst, sess, "run-sched-silent", "msg-sched-silent", "")
	silent.run.Metadata = map[string]string{"bot_origin": "schedule"}
	svc.queueCommitmentRunNotification(store, silent.lease, silent.run)
	var rows int
	if err := store.db.QueryRow(`SELECT count(1) FROM notification_outbox`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("silenced schedule run must not queue generic waiting notice, got %d row(s)", rows)
	}
}

func TestSilencedHubWakeRunDoesNotQueueGenericDoneNotice(t *testing.T) {
	ctx, store, svc, p, inst, _ := notificationDelivererTestService(t)
	wakeSess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
		Title:    "wake",
		Metadata: map[string]string{"client_session_key": "bot_1#xwake-note_123"},
	})
	if err != nil {
		t.Fatal(err)
	}
	silent := newSilentCommitment(t, ctx, store, p, inst, wakeSess, "run-wake-silent", "msg-wake-silent", "")
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusCompleted, CommitmentWaitNone, silent.lease.CommitmentID); err != nil {
		t.Fatal(err)
	}
	svc.queueCommitmentRunNotification(store, silent.lease, silent.run)
	var rows int
	if err := store.db.QueryRow(`SELECT count(1) FROM notification_outbox`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("silenced hub wake run must not queue generic 任务已完成。 notice, got %d row(s)", rows)
	}
}

func TestVerificationNoticeStripsContradictoryDoneStamp(t *testing.T) {
	// Prepending an unverified notice must strip a contradictory leading "做成了。".
	got := prependCommitmentVerificationNotice("做成了。\nRelease 已发布。", "这件还不能确认已经完成：系统没有拿到可核验的结果证据。")
	if strings.Contains(got, "做成了。") {
		t.Fatalf("contradictory 做成了。 survived under unverified notice: %q", got)
	}
	if !strings.Contains(got, "Release 已发布。") {
		t.Fatalf("body lost after stripping completion stamp: %q", got)
	}
}

func TestSilencedHubWakeWithBareDoneStampStaysSilent(t *testing.T) {
	ctx, store, svc, p, inst, _ := notificationDelivererTestService(t)
	wakeSess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
		Title:    "wake",
		Metadata: map[string]string{"client_session_key": "bot_1#xwake-note_abc123"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-wake-done", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID,
		SessionID: wakeSess.ID, Title: "你的 Hub 信箱里有其他 MBot 发来的新消息", Request: "wake",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-wake-done", "maclawsrv", "worker-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusCompleted, CommitmentWaitNone, c.ID); err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-wake-done")
	if err != nil {
		t.Fatal(err)
	}
	msg := Message{
		ID: "msg-wake-done-out", SessionID: wakeSess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		Role: MessageRoleAssistant, Content: "",
		Metadata: map[string]string{"send_to_user": "做成了。", "outcome_results": "NO_UPDATE", "task_outcome": "done"},
	}
	if err := store.SaveMessage(msg); err != nil {
		t.Fatal(err)
	}
	run := &Run{ID: "run-wake-done", TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: wakeSess.ID, Status: RunStatusSucceeded, AssistantMessageID: msg.ID, Metadata: map[string]string{}}
	if err := store.SaveRun(*run); err != nil {
		t.Fatal(err)
	}
	svc.queueCommitmentRunNotification(store, lease, run)

	var rows int
	if err := store.db.QueryRow(`SELECT count(1) FROM notification_outbox WHERE commitment_id=?`, c.ID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("silenced xwake run with bare 做成了。 queued %d outbox rows, want 0", rows)
	}
}

type silentCommitmentFixture struct {
	lease WorkerLease
	run   *Run
}

// newSilentCommitment records a waiting commitment and the round that ran
// for it. The round's own words are what the person would read.
func newSilentCommitment(t *testing.T, ctx context.Context, store *SQLiteStore, p Principal, inst *Instance, sess *Session, runID, msgID, content string) silentCommitmentFixture {
	t.Helper()
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-" + runID, TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID,
		SessionID: sess.ID, Title: "游戏开发", Request: "游戏开发",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, runID, "maclawsrv", "worker-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatal(err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	msg := Message{ID: msgID, SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, Role: MessageRoleAssistant, Content: content}
	if err := store.SaveMessage(msg); err != nil {
		t.Fatal(err)
	}
	run := &Run{ID: runID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID, SessionID: sess.ID, Status: RunStatusSucceeded, AssistantMessageID: msg.ID, Metadata: map[string]string{}}
	if err := store.SaveRun(*run); err != nil {
		t.Fatal(err)
	}
	return silentCommitmentFixture{lease: lease, run: run}
}
