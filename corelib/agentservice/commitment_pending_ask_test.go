package agentservice

import (
	"strings"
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

// A handoff ask has exactly two real answers: the person did the step on
// the computer, or the step is not theirs to do. The chat keeps such an ask
// free text (the phone renders it as a takeover card), so the task list is
// where the choices belong — otherwise the person gets an empty text box
// for a question that only has two answers.
func TestCommitmentProjectionGivesAHandoffAskItsChoices(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	question := "这一步需要你在当前桌面的浏览器里完成登录或验证。登录状态会留在这个浏览器里，完成后这个 MBot 会接着操作。"
	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:               "true",
		sessionMetaPendingAskUserQuestion:       question,
		sessionMetaPendingAskUserInputType:      "text",
		sessionMetaPendingAskUserHandoffAnswers: "1",
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-handoff-ask",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "在示例网站登录",
		Request:   "在示例网站登录后把报表下载下来",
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
	if got == nil || got.PendingAsk == nil {
		t.Fatalf("the duty carries no question: %#v", items)
	}
	if got.PendingAsk.Question != question {
		t.Fatalf("question = %q", got.PendingAsk.Question)
	}
	if !got.PendingAsk.HandoffAnswers {
		t.Fatal("the handoff bit did not reach the projection")
	}
	if len(got.PendingAsk.Options) != 2 {
		t.Fatalf("the handoff ask carries no choices: %#v", got.PendingAsk.Options)
	}
	if got.PendingAsk.Options[0] != "我已完成这一步，请继续" || got.PendingAsk.Options[1] != "这一步我过不去，请帮我换个方式" {
		t.Fatalf("options = %#v", got.PendingAsk.Options)
	}
	if got.PendingAsk.InputType != "choice" {
		t.Fatalf("input_type = %q", got.PendingAsk.InputType)
	}
}

// An ordinary question is not a handoff: it keeps the free-text answer, and
// the task list must not invent choices for it.
func TestCommitmentProjectionLeavesAnOrdinaryAskFree(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:         "true",
		sessionMetaPendingAskUserQuestion: "现在发布，还是先存草稿？",
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-plain-ask",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "发布周报",
		Request:   "把周报发出去",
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
	for i := range items {
		if items[i].ID != c.ID {
			continue
		}
		if items[i].PendingAsk == nil {
			t.Fatal("the duty carries no question")
		}
		if len(items[i].PendingAsk.Options) != 0 {
			t.Fatalf("an ordinary ask grew choices: %#v", items[i].PendingAsk.Options)
		}
		if items[i].PendingAsk.HandoffAnswers {
			t.Fatal("an ordinary ask claims to be a handoff")
		}
		return
	}
	t.Fatalf("the duty is missing from the projection: %#v", items)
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

func TestGetCommitmentProjectionCarriesPendingAskAndHandoffFlag(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	question := "请完成桌面登录后继续。"
	sess.Metadata = map[string]string{
		sessionMetaPendingAskUser:               "true",
		sessionMetaPendingAskUserQuestion:       question,
		sessionMetaPendingAskUserInputType:      "text",
		sessionMetaPendingAskUserHandoffAnswers: "1",
	}
	if err := store.SaveSession(*sess); err != nil {
		t.Fatal(err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-get-proj-handoff",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "登录后台",
		Request:   "登录后导出报表",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, question, c.ID); err != nil {
		t.Fatal(err)
	}

	got, err := svc.GetCommitmentProjection(ctx, p, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PendingAsk == nil || !got.PendingAsk.HandoffAnswers || len(got.PendingAsk.Options) != 2 {
		t.Fatalf("GetCommitmentProjection pending ask = %#v", got.PendingAsk)
	}
}

func TestAnswerCommitmentQuestionRejectsClosedAndPreventsDuplicateWakeups(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-answer-atomic",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "确认方案",
		Request:   "帮我确认部署方案",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, "选方案 A 还是 B？", c.ID); err != nil {
		t.Fatal(err)
	}

	// First answer transitions waiting -> in_progress, resets stale next_action, and schedules one wakeup.
	transitioned1, err := store.AnswerCommitmentQuestionWithTransition(ctx, c.ID, "msg-a1", "方案 A")
	if err != nil || !transitioned1 {
		t.Fatalf("first answer transitioned=%v err=%v", transitioned1, err)
	}
	afterFirst, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterFirst.NextAction != "running" {
		t.Fatalf("after answer next_action = %q, want running", afterFirst.NextAction)
	}
	if !store.HasPendingWakeupForCommitment(ctx, c.ID, "question_answered") {
		t.Fatal("expected atomic question_answered wakeup inside the answer transition transaction")
	}
	// Second answer on the now-in_progress commitment must not transition again or append a duplicate event/wakeup.
	transitioned2, err := store.AnswerCommitmentQuestionWithTransition(ctx, c.ID, "msg-a2", "方案 B")
	if err != nil || transitioned2 {
		t.Fatalf("second answer transitioned=%v err=%v", transitioned2, err)
	}
	var answeredEvents, answerWakeups int
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type='question_answered'`, c.ID).Scan(&answeredEvents); err != nil {
		t.Fatal(err)
	}
	if answeredEvents != 1 {
		t.Fatalf("question_answered event count = %d, want 1", answeredEvents)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason='question_answered'`, c.ID).Scan(&answerWakeups); err != nil {
		t.Fatal(err)
	}
	if answerWakeups != 1 {
		t.Fatalf("question_answered wakeup count = %d, want 1", answerWakeups)
	}

	// Answering a closed commitment must return ErrCommitmentClosed instead of silently succeeding.
	if err := store.CancelCommitment(ctx, c.ID, "user", "不需要了"); err != nil {
		t.Fatal(err)
	}
	if err := svc.AnswerCommitmentQuestion(ctx, p, c.ID, "msg-a3", "方案 A"); err == nil || err != ErrCommitmentClosed {
		t.Fatalf("closed commitment answer err = %v, want ErrCommitmentClosed", err)
	}
}

// A duty parked because the person was using the desktop recorded no question
// (the stop came from the host, not from ask_user). The task list still has to
// say what the duty waits for and offer the one answer that means 「go on」:
// otherwise the person gets a blank reply box and has to guess.
func TestCommitmentProjectionRecoversTheDesktopBusyAskFromChat(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	const hostSentence = "你正在用这个桌面，我这边的桌面操作先停一下，等你交还了我再接着做。"
	if err := store.SaveMessage(Message{
		ID:         "msg_desktop_busy",
		SessionID:  sess.ID,
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		Role:       MessageRoleAssistant,
		Content:    hostSentence + "这一步没能推进。",
		Metadata: map[string]string{
			"send_to_user":      hostSentence + "这一步没能推进。",
			"send_to_user_kind": "report",
		},
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-desktop-busy",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "用 C++ 开发推箱子游戏",
		Request:   "用 C++ 开发一款图形界面的推箱子游戏",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,open_question='' WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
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
			t.Fatal("the waiting duty carries no ask: the task list shows a blank reply box")
		}
		if !strings.Contains(item.PendingAsk.Question, hostSentence) {
			t.Fatalf("question = %q, want the sentence the bot sent the person", item.PendingAsk.Question)
		}
		if len(item.PendingAsk.Options) != 1 || item.PendingAsk.Options[0] != "我已经用完桌面了，请继续" {
			t.Fatalf("options = %#v", item.PendingAsk.Options)
		}
		if item.PendingAsk.InputType != "choice" {
			t.Fatalf("input_type = %q", item.PendingAsk.InputType)
		}
		return
	}
	t.Fatalf("the duty is missing from the projection: %#v", items)
}

// When there is no question and nothing was said, the task still names the
// wait; an empty box is the one thing the task list must not show.
func TestCommitmentProjectionNamesAGenericWait(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)

	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-generic-wait",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     inst.ID,
		SessionID: sess.ID,
		Title:     "整理下载目录",
		Request:   "整理下载目录",
	})
	if err != nil || !ok {
		t.Fatalf("create ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, `UPDATE commitments SET status=?,wait_reason=?,open_question='' WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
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
		if item.PendingAsk == nil || item.PendingAsk.Question != commitmentWaitingHint {
			t.Fatalf("pending ask = %#v, want the generic hint", item.PendingAsk)
		}
		if len(item.PendingAsk.Options) != 0 {
			t.Fatalf("a generic wait grew options: %#v", item.PendingAsk.Options)
		}
		return
	}
	t.Fatalf("the duty is missing from the projection: %#v", items)
}
