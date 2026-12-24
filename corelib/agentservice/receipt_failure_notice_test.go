package agentservice

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// Regression test for Bot 1 (2026-12-24):
// 1. PersistRunReceipt / ReviseMessage must never store or match an empty
//    message ID (which previously overwrote an earlier empty-ID row out of
//    chronological order and left run.AssistantMessageID empty).
// 2. When RunReceiptInFlight is set (FinishExecution owns the receipt),
//    finishCommitmentForRun must defer queueCommitmentRunNotification until
//    PersistRunReceipt lands, so a failed run (e.g. HTTP 402) does not emit
//    a bogus "任务需要你确认后再继续。" bubble ahead of the failure receipt.
// 3. A failed run transitioning into manual_review must not resurrect a stale
//    PendingAsk / open_question from a prior run.
func TestFailedRunReceiptDoesNotEmitPrematureManualReviewOrOverwriteEmptyID(t *testing.T) {
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	failExec := &funcExecutor{fn: func(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error) {
		return nil, errors.New("LLM call failed: HTTP 402 Insufficient Balance")
	}}
	svc, err := NewService(Config{
		DataRoot:    t.TempDir(),
		TokenSecret: "01234567890123456789012345678901",
		TokenTTL:    time.Hour,
	}, store, failExec)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()

	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "T"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "U"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{
		MaclawLLMUrl:   "https://llm.example/v1",
		MaclawLLMKey:   "test-key",
		MaclawLLMModel: "test-model",
	}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Bot 1"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	// Seed a stale PendingAsk on the session (as left over from an earlier run)
	// and a legacy row with an empty ID followed by a later message.
	sess.PendingAsk = &SessionPendingAsk{Question: "旧问题：可以用凭据连 spark1 吗？"}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	if err := store.SaveMessage(Message{
		ID:         "",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    "earlier empty-id row",
		CreatedAt:  time.Now().Add(-2 * time.Minute),
	}); err != nil {
		t.Fatalf("SaveMessage legacy empty id: %v", err)
	}
	if err := store.SaveMessage(Message{
		ID:         "msg_restart_notice",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    "服务刚重启，这项任务接着做。",
		CreatedAt:  time.Now().Add(-1 * time.Minute),
	}); err != nil {
		t.Fatalf("SaveMessage restart notice: %v", err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg_orig",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_1",
		SessionID: sess.ID,
		Title:     "训练有害信息分类模型",
		Request:   "在 spark1 上训练一个有害信息分类模型",
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET open_question=? WHERE id=?`, "旧问题：可以用凭据连 spark1 吗？", c.ID); err != nil {
		t.Fatalf("seed open_question: %v", err)
	}

	finishDone := make(chan struct{})
	run, err := svc.PostMessageAsync(ctx, p, inst.ID, sess.ID, PostMessageInput{
		Content: "可以，直接用已记录的凭据连 spark1",
		Metadata: map[string]string{
			"bot_id":        "bot_1",
			"commitment_id": c.ID,
		},
		FinishExecution: func(fctx context.Context, r *Run, msg *Message, runErr error) {
			defer close(finishDone)
			if r == nil {
				return
			}
			receipt := &Message{
				SessionID:  r.SessionID,
				InstanceID: r.InstanceID,
				Role:       MessageRoleAssistant,
				Content:    "这件我没做完：模型服务 支付或额度问题：Insufficient Balance",
				Metadata:   map[string]string{"receipt": "srv"},
				CreatedAt:  time.Now(),
			}
			if err := svc.PersistRunReceipt(r, receipt); err != nil {
				t.Errorf("PersistRunReceipt: %v", err)
			}
		},
	})
	if err != nil {
		t.Fatalf("PostMessageAsync: %v", err)
	}
	<-finishDone

	// 1. Verify the failure receipt got a real ID, was appended at the END
	//    (did not overwrite the earlier empty-id row), and no bogus
	//    "任务需要你确认后再继续。" message was created.
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(msgs) == 0 {
		t.Fatalf("expected messages in session")
	}
	if msgs[0].Content != "earlier empty-id row" {
		t.Fatalf("earlier empty-id row was overwritten: msgs[0]=%+v", msgs[0])
	}
	var receiptMsg *Message
	for i := range msgs {
		if strings.Contains(msgs[i].Content, "任务需要你确认后再继续") {
			t.Fatalf("unexpected bogus manual_review notification in session: %+v", msgs[i])
		}
		if strings.Contains(msgs[i].Content, "Insufficient Balance") {
			receiptMsg = &msgs[i]
		}
	}
	if receiptMsg == nil {
		t.Fatalf("failure receipt missing from session: %+v", msgs)
	}
	if strings.TrimSpace(receiptMsg.ID) == "" {
		t.Fatalf("failure receipt still has empty ID: %+v", receiptMsg)
	}
	if msgs[len(msgs)-1].ID != receiptMsg.ID {
		t.Fatalf("failure receipt should be the last message, got last=%+v receipt=%+v", msgs[len(msgs)-1], receiptMsg)
	}

	// 2. Verify run.AssistantMessageID was populated with the receipt's ID.
	storedRun, err := store.GetRun(p.TenantID, p.UserID, inst.ID, run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if storedRun.AssistantMessageID != receiptMsg.ID {
		t.Fatalf("run.AssistantMessageID=%q want %q", storedRun.AssistantMessageID, receiptMsg.ID)
	}

	// 3. Verify the stale open_question was cleared on the failed commitment.
	gotC, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if gotC.OpenQuestion != "" {
		t.Fatalf("failed commitment kept stale open_question=%q", gotC.OpenQuestion)
	}
}

type funcExecutor struct {
	fn func(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error)
}

func (f *funcExecutor) Execute(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error) {
	return f.fn(ctx, req)
}

func TestDesktopDeliverablesSkipsLongJobWatchCheck(t *testing.T) {
	cb := &coreAgentCallbacks{
		userText: "这一轮是后台长任务的定时巡查",
		messageMetadata: map[string]string{
			"bot_phase":      "execute",
			"long_job_watch": "check",
			"control_input":  "true",
		},
	}
	if cb.desktopDeliverablesApply() {
		t.Fatalf("expected desktopDeliverablesApply=false for long_job_watch=check")
	}
}
