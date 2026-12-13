package agentservice

import (
	"testing"
)

// A duty parked on the person used to say only 「等待回复」 in the task list.
// The question and the choices the bot offered lived in the chat, so a person
// who missed them had nowhere to answer and the duty hung. The projection
// carries them, so the task list can offer the same buttons under the task.
func TestCommitmentProjectionCarriesThePendingAsk(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	// The session is parked on a question with two choices.
	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "Mac mini 现在够不到。你方便怎么给？",
		sessionMetaPendingAskUserOptions:  `["A: 告诉我 mini 的 IP","B: 我去把 mini 唤醒"]`,
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-pending-ask",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "训练意图分类头",
		Request:   "用 macmini 训练一个意图分类头",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatal(err)
	}

	items, err := svc.ListCommitmentProjectionsForPrincipal(ctx, p, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got *CommitmentProjection
	for i := range items {
		if items[i].ID == c.ID {
			got = &items[i]
			break
		}
	}
	if got == nil {
		t.Fatalf("the duty is missing from the projection: %#v", items)
	}
	if got.PendingAsk == nil {
		t.Fatal("the duty carries no question: the task list cannot answer it")
	}
	if got.PendingAsk.Question != "Mac mini 现在够不到。你方便怎么给？" {
		t.Fatalf("question = %q", got.PendingAsk.Question)
	}
	if len(got.PendingAsk.Options) != 2 || got.PendingAsk.Options[0] != "A: 告诉我 mini 的 IP" {
		t.Fatalf("options = %#v", got.PendingAsk.Options)
	}
}

// A duty that waits on something else is not a question. A timer wait must
// not borrow the session question, or the task list offers buttons for a
// wake-up nobody asked for.
func TestCommitmentProjectionLeavesOtherWaitsAlone(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "现在发布，还是先保存草稿？",
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-timer-wait",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "明早生成早报",
		Request:   "明早生成早报",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitTimer, c.ID); err != nil {
		t.Fatal(err)
	}

	items, err := svc.ListCommitmentProjectionsForPrincipal(ctx, p, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID == c.ID && item.PendingAsk != nil {
			t.Fatalf("a timer wait carries a question: %#v", item.PendingAsk)
		}
	}
}

// The duty's own question and the session's choices belong together. The
// duty records what it waits for (2026-12-13: 「你到 Windows 前跟我说一声」
// is written onto the card), and the session keeps the buttons that go with
// that question. The task list needs both, or it offers the question with no
// way to answer it.
func TestCommitmentProjectionKeepsTheChoicesOfItsOwnQuestion(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	question := "你到 Windows 前跟我说一声，我再开隧道"
	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: question,
		sessionMetaPendingAskUserOptions:  `["A: 我已经在电脑前面了","B: 稍等，我还在路上"]`,
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-own-question-choices",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "开隧道",
		Request:   "开隧道",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, question, c.ID); err != nil {
		t.Fatal(err)
	}

	items, err := svc.ListCommitmentProjectionsForPrincipal(ctx, p, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID != c.ID {
			continue
		}
		if item.PendingAsk == nil {
			t.Fatal("the duty carries no question")
		}
		if item.PendingAsk.Question != question {
			t.Fatalf("question = %q, want %q", item.PendingAsk.Question, question)
		}
		if len(item.PendingAsk.Options) != 2 || item.PendingAsk.Options[0] != "A: 我已经在电脑前面了" {
			t.Fatalf("options = %#v: the buttons belong to this question", item.PendingAsk.Options)
		}
		return
	}
	t.Fatalf("the duty is missing from the projection: %#v", items)
}

// A session parked on a different question must not lend its buttons to the
// duty's question: answering with them would answer something else.
func TestCommitmentProjectionLeavesForeignChoicesAlone(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "这是另一个问题",
		sessionMetaPendingAskUserOptions:  `["A: 不相关"]`,
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-foreign-choices",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "别的任务",
		Request:   "别的任务",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, "现在发布，还是先保存草稿？", c.ID); err != nil {
		t.Fatal(err)
	}

	items, err := svc.ListCommitmentProjectionsForPrincipal(ctx, p, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID != c.ID {
			continue
		}
		if item.PendingAsk == nil || item.PendingAsk.Question != "现在发布，还是先保存草稿？" {
			t.Fatalf("pending ask = %#v", item.PendingAsk)
		}
		if len(item.PendingAsk.Options) != 0 {
			t.Fatalf("options = %#v: they answer another question", item.PendingAsk.Options)
		}
		return
	}
	t.Fatalf("the duty is missing from the projection: %#v", items)
}

// The duty's own question wins over the session's. The commitment says
// what it waits for; the session may still be parked on an older question.
func TestCommitmentProjectionPrefersTheDutyQuestion(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "会话里的旧问题",
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-own-question",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "发布知乎文章",
		Request:   "发布知乎文章",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, "现在发布，还是先保存草稿？", c.ID); err != nil {
		t.Fatal(err)
	}

	items, err := svc.ListCommitmentProjectionsForPrincipal(ctx, p, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.ID != c.ID {
			continue
		}
		if item.PendingAsk == nil || item.PendingAsk.Question != "现在发布，还是先保存草稿？" {
			t.Fatalf("pending ask = %#v", item.PendingAsk)
		}
		return
	}
	t.Fatalf("the duty is missing from the projection: %#v", items)
}
