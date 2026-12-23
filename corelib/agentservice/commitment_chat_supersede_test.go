package agentservice

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestRetireSupersededWaitingCommitmentsOnChatReply(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	p := Principal{TenantID: "t1", UserID: "u1"}
	sess := Session{ID: "sess-bot7", TenantID: p.TenantID, UserID: p.UserID, InstanceID: "inst-7", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := store.SaveSession(sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	// 1. Old waiting (user_input) commitment on sess-bot7.
	oldC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-old",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_7",
		SessionID: sess.ID,
		Title:     "发帖任务",
		Request:   "发到小红书和知乎",
	})
	if err != nil {
		t.Fatalf("CreateCommitment old: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?, wait_reason=?, active_run_id='', updated_at=? WHERE id=?`,
		CommitmentStatusWaiting, CommitmentWaitUserInput, time.Now().Add(-2*time.Minute).Unix(), oldC.ID); err != nil {
		t.Fatalf("park oldC: %v", err)
	}

	// 2. Background timer commitment on the same session must NOT be retired.
	timerC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		ID:        ScheduleCommitmentID("sched-1"),
		MessageID: ScheduleCommitmentMessageID("sched-1"),
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_7",
		SessionID: sess.ID,
		Title:     "定时巡检",
		Request:   "每天巡检",
	})
	if err != nil {
		t.Fatalf("CreateCommitment timer: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?, wait_reason=?, active_run_id='' WHERE id=?`,
		CommitmentStatusWaiting, CommitmentWaitTimer, timerC.ID); err != nil {
		t.Fatalf("park timerC: %v", err)
	}

	// 3. New user chat turn creates a new commitment and retires oldC, keeping timerC intact.
	svc := &Service{store: store}
	newMsg := Message{ID: "msg-new", SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, Role: MessageRoleUser, Content: "确认发布到知乎", CreatedAt: time.Now().UTC()}
	newRun := Run{ID: "run-new", SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: "inst-7", Metadata: map[string]string{"bot_id": "bot_7"}}
	svc.shadowCreateCommitmentForRun(ctx, p, "inst-7", sess.ID, newMsg.Content, map[string]string{"bot_id": "bot_7"}, newMsg, newRun)

	gotOld, err := store.GetCommitment(ctx, oldC.ID)
	if err != nil {
		t.Fatalf("GetCommitment old: %v", err)
	}
	if gotOld.Status != CommitmentStatusClosed {
		t.Fatalf("expected old waiting commitment to be closed, got status=%s wait=%s", gotOld.Status, gotOld.WaitReason)
	}

	gotTimer, err := store.GetCommitment(ctx, timerC.ID)
	if err != nil {
		t.Fatalf("GetCommitment timer: %v", err)
	}
	if gotTimer.Status != CommitmentStatusWaiting || gotTimer.WaitReason != CommitmentWaitTimer {
		t.Fatalf("expected timer commitment to stay waiting/timer, got status=%s wait=%s", gotTimer.Status, gotTimer.WaitReason)
	}
}

func TestListCommitmentsSelfHealsResidualWaitingAnsweredInChat(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer store.Close()

	p := Principal{TenantID: "t1", UserID: "u1"}
	sess := Session{ID: "sess-heal", TenantID: p.TenantID, UserID: p.UserID, InstanceID: "inst-7", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	if err := store.SaveSession(sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}

	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-orig",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_7",
		SessionID: sess.ID,
		Title:     "旧任务",
		Request:   "帮我发帖",
	})
	if err != nil {
		t.Fatalf("CreateCommitment: %v", err)
	}
	parkedAt := time.Now().UTC().Add(-5 * time.Minute)
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?, wait_reason=?, active_run_id='', updated_at=? WHERE id=?`,
		CommitmentStatusWaiting, CommitmentWaitUserInput, parkedAt.Unix(), c.ID); err != nil {
		t.Fatalf("park c: %v", err)
	}

	// User already replied in chat after parkedAt.
	if err := store.SaveMessage(Message{
		ID:        "msg-chat-reply",
		SessionID: sess.ID,
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		Role:      MessageRoleUser,
		Content:   "确认发布",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	svc := &Service{store: store}
	projs, err := svc.ListCommitmentProjectionsForPrincipal(ctx, p, 20)
	if err != nil {
		t.Fatalf("ListCommitmentProjectionsForPrincipal: %v", err)
	}
	if len(projs) != 1 || projs[0].Status != CommitmentStatusClosed {
		t.Fatalf("expected residual waiting commitment to self-heal to closed, got %+v", projs)
	}
}
