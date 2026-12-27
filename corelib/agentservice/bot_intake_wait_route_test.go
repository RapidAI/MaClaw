package agentservice

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func parkWaitingCommitmentForRoute(t *testing.T, ctx context.Context, store *SQLiteStore, svc *Service, p Principal, inst *Instance, sess *Session, botID, messageID, title, question string, options []string) Commitment {
	t.Helper()
	md := map[string]string{
		sessionMetaPendingAskUser:          "true",
		sessionMetaPendingAskUserQuestion:  question,
		sessionMetaPendingAskUserInputType: "choice",
	}
	if len(options) > 0 {
		data, err := json.Marshal(options)
		if err != nil {
			t.Fatal(err)
		}
		md[sessionMetaPendingAskUserOptions] = string(data)
	}
	sess.Metadata = md
	if err := store.SaveSession(*sess); err != nil {
		t.Fatalf("SaveSession: %v", err)
	}
	c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: messageID,
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     botID,
		SessionID: sess.ID,
		Title:     title,
		Request:   title,
	})
	if err != nil || !ok {
		t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?", CommitmentStatusWaiting, CommitmentWaitUserInput, question, c.ID); err != nil {
		t.Fatalf("park commitment: %v", err)
	}
	c.Status = CommitmentStatusWaiting
	c.WaitReason = CommitmentWaitUserInput
	c.OpenQuestion = question
	return c
}

func TestRouteWaitingReplyMatchesOptionsAndResumeKeywords(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	const botID = "bot_route"
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, botID, "msg-route-option", "整理周报", "这次用哪个路径？", []string{"继续用 InferX", "先观察"})

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c}, "B", "zh")
	if !handled {
		t.Fatal("an option letter must be routed deterministically")
	}
	if out.Kind != "continue" || out.CommitmentID != c.ID || out.Answer != "先观察" {
		t.Fatalf("option reply = %+v, want continue to %s with the option label", out, c.ID)
	}
	out, handled = svc.routeWaitingReply(ctx, []Commitment{c}, "先观察", "zh")
	if !handled || out.Answer != "先观察" {
		t.Fatalf("exact option reply = %+v handled=%v", out, handled)
	}
	if _, handled := svc.routeWaitingReply(ctx, []Commitment{c}, "顺便帮我查一下明天的天气", "zh"); handled {
		t.Fatal("a new instruction must not be claimed as an answer")
	}

	// A recheck wait resumes on a short condition-cleared line, but not on a
	// new order that merely starts with 继续.
	c.Status = CommitmentStatusWaiting
	c.WaitReason = CommitmentWaitRecheck
	c.OpenQuestion = "等你用完桌面我再继续。"
	out, handled = svc.routeWaitingReply(ctx, []Commitment{c}, "用完了", "zh")
	if !handled || out.Kind != "continue" || out.CommitmentID != c.ID {
		t.Fatalf("recheck resume = %+v handled=%v, want continue to %s", out, handled, c.ID)
	}
	if _, handled := svc.routeWaitingReply(ctx, []Commitment{c}, "继续帮我写一篇周报", "zh"); handled {
		t.Fatalf("a new order starting with 继续 must not resume the recheck wait: %+v", out)
	}
}

func TestRouteWaitingReplyAsksWhichTaskWhenAmbiguous(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_ambiguous"
	c1 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-route-a", "整理周报", "要不要继续？", []string{"继续", "先停"})
	c2 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-route-b", "整理月报", "要不要继续？", []string{"继续", "先停"})

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, "继续", "zh")
	if !handled {
		t.Fatal("an ambiguous answer must be handled by asking, not dropped")
	}
	if out.Kind != "ask" || out.CommitmentID != "" {
		t.Fatalf("ambiguous reply = %+v, want an ask naming no commitment", out)
	}
	if !strings.Contains(out.Told, "整理周报") || !strings.Contains(out.Told, "整理月报") {
		t.Fatalf("clarify text = %q, want both task titles", out.Told)
	}
}

func TestRouteWaitingReplySingleFreeTextAnswer(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	const botID = "bot_route_free"
	const question = "Mac mini 现在够不到。你方便怎么给？"
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, botID, "msg-route-free", "训练意图分类头", question, nil)

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c}, "已经存入知识库，你检索下", "zh")
	if !handled {
		t.Fatal("a reply to the single open question must be routed")
	}
	if out.Kind != "continue" || out.CommitmentID != c.ID || out.Answer != "已经存入知识库，你检索下" {
		t.Fatalf("free answer = %+v", out)
	}
}

func TestRouteWaitingReplyAsksWhichRecheckWhenSeveralWait(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_rechecks"
	c1 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-route-r1", "桌面任务", "等你用完桌面。", nil)
	c2 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-route-r2", "机器任务", "等机器回来。", nil)
	for _, id := range []string{c1.ID, c2.ID} {
		if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET wait_reason=? WHERE id=?", CommitmentWaitRecheck, id); err != nil {
			t.Fatalf("park recheck: %v", err)
		}
	}
	c1.WaitReason = CommitmentWaitRecheck
	c2.WaitReason = CommitmentWaitRecheck

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, "用完了", "zh")
	if !handled {
		t.Fatal("a keyword matching several rechecks must be handled by asking")
	}
	if out.Kind != "ask" || out.CommitmentID != "" {
		t.Fatalf("ambiguous recheck resume = %+v, want an ask naming no commitment", out)
	}
	if !strings.Contains(out.Told, "桌面任务") || !strings.Contains(out.Told, "机器任务") {
		t.Fatalf("clarify text = %q, want both task titles", out.Told)
	}
}

func TestRouteWaitingReplyPrefersAnExplicitOptionOverAResumeKeyword(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_precedence"
	question := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-route-q", "整理周报", "要不要继续？", []string{"继续", "先停"})
	recheck := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-route-rc", "等机器", "等机器回来。", nil)
	if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET wait_reason=? WHERE id=?", CommitmentWaitRecheck, recheck.ID); err != nil {
		t.Fatalf("park recheck: %v", err)
	}
	recheck.WaitReason = CommitmentWaitRecheck

	out, handled := svc.routeWaitingReply(ctx, []Commitment{question, recheck}, "继续", "zh")
	if !handled {
		t.Fatal("the explicit option must be routed")
	}
	if out.Kind != "continue" || out.CommitmentID != question.ID || out.Answer != "继续" {
		t.Fatalf("reply = %+v, want the offered option on %s instead of resuming the recheck", out, question.ID)
	}
}

func TestIntakeBotMessageRoutesAnOptionBeforeTheClassifier(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	const botID = "bot_route_intake"
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, botID, "msg-route-intake", "整理周报", "这次用哪个路径？", []string{"继续用 InferX", "先观察"})
	miss := func(context.Context, string, string) (string, error) {
		return "", context.DeadlineExceeded
	}
	out, err := svc.IntakeBotMessage(ctx, p, inst.ID, BotIntakeInput{
		BotID:   botID,
		Content: "B",
		Phase:   "chat",
	}, miss)
	if err != nil {
		t.Fatalf("IntakeBotMessage: %v", err)
	}
	if out.Kind != "continue" || out.CommitmentID != c.ID || out.Answer != "先观察" {
		t.Fatalf("intake = %+v, want the deterministic option answer even when the classifier is down", out)
	}
}

func TestRouteWaitingReplyMarkersAndConfirmPolarity(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	const botID = "bot_route_markers"
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, botID, "msg-route-markers", "整理周报", "这次用哪个路径？", []string{"继续用 InferX", "换成本地路径", "先观察"})
	cases := map[string]string{
		"第一个":   "继续用 InferX",
		"A)":    "继续用 InferX",
		"(2)":   "换成本地路径",
		"（3）":   "先观察",
		"选B":    "换成本地路径",
		"选项2":   "换成本地路径",
		"first": "继续用 InferX",
		"第2个":   "换成本地路径",
	}
	for content, want := range cases {
		out, handled := svc.routeWaitingReply(ctx, []Commitment{c}, content, "zh")
		if !handled || out.Kind != "continue" || out.CommitmentID != c.ID || out.Answer != want {
			t.Errorf("route %q = %+v handled=%v, want %q", content, out, handled, want)
		}
	}

	ctx2, store2, svc2, p2, inst2, sess2 := notificationDelivererTestService(t)
	confirm := parkWaitingCommitmentForRoute(t, ctx2, store2, svc2, p2, inst2, sess2, "bot_route_confirm", "msg-route-confirm", "发布前确认", "要不要继续？", []string{"确认", "取消"})
	for content, want := range map[string]string{"好的": "确认", "ok": "确认", "不要": "取消", "算了": "取消"} {
		out, handled := svc2.routeWaitingReply(ctx2, []Commitment{confirm}, content, "zh")
		if !handled || out.Kind != "continue" || out.CommitmentID != confirm.ID || out.Answer != want {
			t.Errorf("confirm %q = %+v handled=%v, want %q", content, out, handled, want)
		}
	}
}

func TestRouteWaitingReplyMultiCandidateKeywordScorePicksUniqueWinner(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_score"
	c1 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-score-a", "整理知识库", "知识库里的资料要怎么处理？", nil)
	c2 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-score-b", "整理报销单", "桌面上的报销单要怎么处理？", nil)

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, "已经存入知识库，你检索下", "zh")
	if !handled || out.Kind != "continue" || out.CommitmentID != c1.ID || out.Answer != "已经存入知识库，你检索下" {
		t.Fatalf("scored reply = %+v handled=%v, want the knowledge-base commitment %s", out, handled, c1.ID)
	}
}

func TestRouteWaitingReplyClarifyOptionsCarryActionableReplies(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_clarify"
	c1 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-clarify-a", "整理周报", "要不要继续？", []string{"继续", "先停"})
	c2 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-clarify-b", "整理月报", "要不要继续？", []string{"继续", "先停"})

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, "继续", "zh")
	if !handled || out.Kind != "ask" || out.CommitmentID != "" {
		t.Fatalf("ambiguous clarify = %+v handled=%v, want an ask naming no commitment", out, handled)
	}
	if len(out.AskOptions) != 3 {
		t.Fatalf("clarify options = %#v, want two candidates plus the new-task choice", out.AskOptions)
	}
	var replyZhoubao, replyYuebao, newTask string
	for _, option := range out.AskOptions {
		switch {
		case strings.Contains(option, "回复「整理周报」"):
			replyZhoubao = option
		case strings.Contains(option, "回复「整理月报」"):
			replyYuebao = option
		case strings.Contains(option, "这是新任务"):
			newTask = option
		}
	}
	if replyZhoubao == "" || replyYuebao == "" || newTask == "" {
		t.Fatalf("clarify options = %#v, want both candidate replies and a new-task choice", out.AskOptions)
	}
	if !strings.Contains(replyZhoubao, "继续") || !strings.Contains(replyYuebao, "继续") {
		t.Fatalf("clarify options lost the original words: %#v", out.AskOptions)
	}

	routed, ok := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, replyZhoubao, "zh")
	if !ok || routed.Kind != "continue" || routed.CommitmentID != c1.ID || routed.Answer != "继续" {
		t.Fatalf("clicked candidate = %+v ok=%v, want the weekly-report answer", routed, ok)
	}
	routedNew, ok := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, newTask, "zh")
	if !ok || routedNew.Kind != "new" || routedNew.Instruction != "继续" || routedNew.Phase != "execute" {
		t.Fatalf("clicked new-task option = %+v ok=%v, want a new task with the original words", routedNew, ok)
	}
	if title, answer, ok := parseWaitClarifyReply("Reply to \"整理周报\": 继续"); !ok || title != "整理周报" || answer != "继续" {
		t.Fatalf("english clarify reply = (%q,%q,%v)", title, answer, ok)
	}
	if original, ok := parseWaitClarifyNewTask("None of these — it's a new task: 写一份周报"); !ok || original != "写一份周报" {
		t.Fatalf("english new-task option = (%q,%v)", original, ok)
	}
}

func TestClarifyIssuedRecordsClarifyForAndExpiresAfterThirtyMinutes(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_clarify_ttl"
	c1 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-clarify-ttl-a", "整理周报", "要不要继续？", []string{"继续", "先停"})
	c2 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-clarify-ttl-b", "整理月报", "要不要继续？", []string{"继续", "先停"})

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, "继续", "zh")
	if !handled || out.Kind != "ask" || len(out.AskOptions) != 3 {
		t.Fatalf("clarify = %+v handled=%v", out, handled)
	}
	var payloadRaw string
	if err := store.db.QueryRowContext(ctx, "SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type=? ORDER BY rowid DESC LIMIT 1", c1.ID, commitmentEventWaitClarifyIssued).Scan(&payloadRaw); err != nil {
		t.Fatalf("clarify_for event missing: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(payloadRaw), &payload); err != nil {
		t.Fatalf("decode clarify_for payload: %v", err)
	}
	clarifyFor, ok := payload["clarify_for"].([]any)
	seenIDs := map[string]bool{}
	for _, value := range clarifyFor {
		if id, ok := value.(string); ok {
			seenIDs[id] = true
		}
	}
	if !ok || len(clarifyFor) != 2 || !seenIDs[c1.ID] || !seenIDs[c2.ID] {
		t.Fatalf("clarify_for = %#v, want both waiting commitments", payload["clarify_for"])
	}
	if expiresAt, ok := payload["expires_at"].(float64); !ok || expiresAt <= 0 {
		t.Fatalf("clarify expires_at = %#v, want a future deadline", payload["expires_at"])
	}
	// The clarification is a question only: the original waits are untouched.
	for _, id := range []string{c1.ID, c2.ID} {
		got, err := store.GetCommitment(ctx, id)
		if err != nil || got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserInput {
			t.Fatalf("commitment %s changed while clarifying: %+v err=%v", id, got, err)
		}
	}

	var replyZhoubao string
	for _, option := range out.AskOptions {
		if strings.Contains(option, "回复「整理周报」") {
			replyZhoubao = option
		}
	}
	if replyZhoubao == "" {
		t.Fatalf("clarify options = %#v, want the weekly-report option", out.AskOptions)
	}
	// Expire the card by moving its deadline into the past.
	rows, err := store.db.QueryContext(ctx, "SELECT id, payload_json FROM commitment_events WHERE type=?", commitmentEventWaitClarifyIssued)
	if err != nil {
		t.Fatalf("query clarify events: %v", err)
	}
	type clarifyEvent struct{ id, payload string }
	var events []clarifyEvent
	for rows.Next() {
		var e clarifyEvent
		if err := rows.Scan(&e.id, &e.payload); err != nil {
			rows.Close()
			t.Fatalf("scan clarify event: %v", err)
		}
		events = append(events, e)
	}
	rows.Close()
	if len(events) == 0 {
		t.Fatal("clarify events = 0, want the issued card recorded")
	}
	for _, e := range events {
		var decoded map[string]any
		if err := json.Unmarshal([]byte(e.payload), &decoded); err != nil {
			t.Fatalf("decode event payload: %v", err)
		}
		decoded["expires_at"] = 1
		updated, err := json.Marshal(decoded)
		if err != nil {
			t.Fatalf("marshal event payload: %v", err)
		}
		if _, err := store.db.ExecContext(ctx, "UPDATE commitment_events SET payload_json=? WHERE id=?", string(updated), e.id); err != nil {
			t.Fatalf("expire clarify event: %v", err)
		}
	}

	routed, ok := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, replyZhoubao, "zh")
	if !ok || routed.Kind != "new" || routed.Instruction != "继续" || routed.Reason != "clarify expired" {
		t.Fatalf("expired clarify click = %+v ok=%v, want the original words as a new task", routed, ok)
	}
	for _, id := range []string{c1.ID, c2.ID} {
		got, err := store.GetCommitment(ctx, id)
		if err != nil || got.Status != CommitmentStatusWaiting || got.WaitReason != CommitmentWaitUserInput {
			t.Fatalf("commitment %s must stay waiting after an expired clarify click: %+v err=%v", id, got, err)
		}
	}
}

func TestRouteWaitingReplyLowInfoSingleOpenQuestionAsksClarify(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	const botID = "bot_route_lowinfo"
	const question = "Mac mini 现在够不到。你方便怎么给？"
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, botID, "msg-route-lowinfo", "训练意图分类头", question, nil)

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c}, "好的", "zh")
	if !handled || out.Kind != "ask" || out.CommitmentID != "" {
		t.Fatalf("low-info reply = %+v handled=%v, want a clarify ask instead of claiming it as the answer", out, handled)
	}
	if len(out.AskOptions) != 2 {
		t.Fatalf("clarify options = %#v, want the candidate reply and the new-task choice", out.AskOptions)
	}
	joined := strings.Join(out.AskOptions, "|")
	if !strings.Contains(joined, "回复「训练意图分类头」：好的") || !strings.Contains(joined, "都不是，这是新任务：好的") {
		t.Fatalf("clarify options = %q, want the candidate reply and the new-task choice carrying the original words", joined)
	}
}

func TestRouteWaitingReplyAmbiguousFreeTextRecordsClarifyEvents(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_free_clarify"
	c1 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-free-clarify-a", "整理周报", "要不要继续？", nil)
	c2 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-free-clarify-b", "整理月报", "要不要继续？", nil)

	out, handled := svc.routeWaitingReply(ctx, []Commitment{c1, c2}, "好的", "zh")
	if !handled || out.Kind != "ask" || out.CommitmentID != "" {
		t.Fatalf("ambiguous free-text reply = %+v handled=%v, want a clarify ask", out, handled)
	}
	// Every clarify path must record wait_clarify_issued; otherwise the card
	// never expires and a late click answers a waiting task by guess.
	for _, id := range []string{c1.ID, c2.ID} {
		var count int
		if err := store.db.QueryRowContext(ctx, "SELECT COUNT(1) FROM commitment_events WHERE commitment_id=? AND type=?", id, commitmentEventWaitClarifyIssued).Scan(&count); err != nil {
			t.Fatalf("count clarify events for %s: %v", id, err)
		}
		if count != 1 {
			t.Fatalf("clarify events for %s = %d, want 1", id, count)
		}
	}
}

func TestWaitClarifyExpiredMatchesTheClickedCard(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	c := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess, "bot_wait_clarify_match", "msg-wait-clarify-match", "整理周报", "要不要继续？", nil)
	appendClarify := func(title, original string, expires int64) {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"clarify_for": []string{c.ID},
			"titles":      []string{title},
			"original":    original,
			"expires_at":  expires,
		})
		if err != nil {
			t.Fatalf("marshal clarify payload: %v", err)
		}
		if err := store.AppendCommitmentEvent(ctx, c.ID, commitmentEventWaitClarifyIssued, "test", string(payload)); err != nil {
			t.Fatalf("AppendCommitmentEvent: %v", err)
		}
	}
	appendClarify("整理周报", "继续", 1)
	appendClarify("整理月报", "先停", time.Now().UTC().Add(time.Hour).Unix())

	if !svc.waitClarifyExpired(ctx, c.ID, "整理周报", "继续") {
		t.Fatal("the clicked expired card must stay expired even after a newer clarify event")
	}
	if svc.waitClarifyExpired(ctx, c.ID, "整理月报", "先停") {
		t.Fatal("the newer card must not be treated as expired")
	}
	if svc.waitClarifyExpired(ctx, c.ID, "其他任务", "继续") {
		t.Fatal("a card that was never issued must not be treated as expired")
	}
}

func TestRouteWaitingReplySkipsUnaskedHubWakeAndDelegate(t *testing.T) {
	ctx, store, svc, p, inst, _ := notificationDelivererTestService(t)
	const botID = "bot_route_hub_internal"

	parkUnasked := func(clientKey, messageID, title, question string) Commitment {
		t.Helper()
		sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
			Title:    title,
			Metadata: map[string]string{"client_session_key": clientKey},
		})
		if err != nil {
			t.Fatalf("CreateSession(%s): %v", clientKey, err)
		}
		c, ok, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
			MessageID: messageID,
			TenantID:  p.TenantID,
			UserID:    p.UserID,
			BotID:     botID,
			SessionID: sess.ID,
			Title:     title,
			Request:   title,
		})
		if err != nil || !ok {
			t.Fatalf("CreateCommitmentIdempotent ok=%v err=%v", ok, err)
		}
		if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET status=?,wait_reason=?,open_question=? WHERE id=?", CommitmentStatusWaiting, CommitmentWaitUserInput, question, c.ID); err != nil {
			t.Fatalf("park commitment: %v", err)
		}
		c.Status = CommitmentStatusWaiting
		c.WaitReason = CommitmentWaitUserInput
		c.OpenQuestion = question
		return c
	}

	cWake := parkUnasked(botID+"#xwake-note_1", "msg-hub-wake", "你的 Hub 信箱里有其他 MBot 发来的新消息...", "这一步没能推进。云桌面连不上，重试也没用。")
	cDel := parkUnasked(botID+"#xdel-note_2", "msg-hub-del", "你之前做的实测截图还没发...", "这一步没能推进。云桌面连不上，重试也没用。")

	if out, handled := svc.routeWaitingReply(ctx, []Commitment{cWake, cDel}, "云桌面好了吗", "zh"); handled {
		t.Fatalf("unasked hub wake/delegate waits should not hijack human chat, got %+v", out)
	}

	// intakeOpenCommitments must also hide unasked internal wakes and
	// delegates so neither pendingAnswerCommitment nor the LLM classifier
	// sees them as open user duties.
	openList, _ := svc.intakeOpenCommitments(ctx, p, botID, inst.ID)
	for _, item := range openList {
		if item.ID == cWake.ID || item.ID == cDel.ID {
			t.Fatalf("intakeOpenCommitments leaked unasked hub dispatch commitment %s", item.ID)
		}
	}

	// An internal wake parked on CommitmentWaitRecheck must not hijack a bare
	// resume keyword ("继续") in direct human chat either.
	cWakeRecheck := cWake
	cWakeRecheck.WaitReason = CommitmentWaitRecheck
	if out, handled := svc.routeWaitingReply(ctx, []Commitment{cWakeRecheck}, "继续", "zh"); handled {
		t.Fatalf("internal wake recheck wait should not hijack human resume keyword, got %+v", out)
	}

	// A delegated turn that explicitly asked the human (pending_ask set) must
	// still be answerable.
	delAskSess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
		Title: "del-ask",
	})
	if err != nil {
		t.Fatalf("CreateSession del-ask: %v", err)
	}
	cDelAsk := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, delAskSess, botID, "msg-hub-del-ask", "协助登录验证", "请确认是否继续？", []string{"确认", "取消"})
	delAskSess.Metadata["client_session_key"] = botID + "#xdel-note_3"
	if err := store.SaveSession(*delAskSess); err != nil {
		t.Fatalf("SaveSession del-ask: %v", err)
	}
	out, handled := svc.routeWaitingReply(ctx, []Commitment{cWake, cDel, cDelAsk}, "确认", "zh")
	if !handled || out.Kind != "continue" || out.CommitmentID != cDelAsk.ID || out.Answer != "确认" {
		t.Fatalf("explicitly asked delegate reply = %+v handled=%v, want continue %s", out, handled, cDelAsk.ID)
	}
}

func TestRouteWaitingReplyMultiCandidateStaleWaitsFallThroughToClassifier(t *testing.T) {
	ctx, store, svc, p, inst, sess1 := notificationDelivererTestService(t)
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	const botID = "bot_route_stale_multi"
	c1 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess1, botID, "msg-stale-1", "任务一", "云桌面连不上，先暂停了。", nil)
	c2 := parkWaitingCommitmentForRoute(t, ctx, store, svc, p, inst, sess2, botID, "msg-stale-2", "任务二", "云桌面连不上，先暂停了。", nil)
	staleAt := time.Now().UTC().Add(-2 * time.Hour)
	c1.UpdatedAt = staleAt
	c2.UpdatedAt = staleAt

	classify := func(_ context.Context, _, _ string) (string, error) {
		return `{"kind":"new"}`, nil
	}
	if out, handled := svc.routeWaitingReplyWithOptions(ctx, []Commitment{c1, c2}, "云桌面怎么又断了", "zh", "", classify, false); handled {
		t.Fatalf("stale tied waits with classifier should fall through instead of ambushing with clarify, got %+v", out)
	}
}

func TestRetireUnaskedInternalWakeWaitClosesBlockedWake(t *testing.T) {
	ctx, store, svc, p, inst, _ := notificationDelivererTestService(t)
	const botID = "bot_retire_wake"
	wakeSess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
		Title:    "wake",
		Metadata: map[string]string{"client_session_key": botID + "#xwake-note_99"},
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-retire-wake",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     botID,
		SessionID: wakeSess.ID,
		Title:     "你的 Hub 信箱里有其他 MBot 发来的新消息...",
		Request:   "你的 Hub 信箱里有其他 MBot 发来的新消息...",
	})
	if err != nil {
		t.Fatalf("CreateCommitmentIdempotent: %v", err)
	}
	if _, err := store.BeginExecution(ctx, c.ID, "run-retire-wake", "maclawsrv", "worker-1", time.Minute); err != nil {
		t.Fatalf("BeginExecution: %v", err)
	}
	lease, err := store.ActiveLeaseForRun(ctx, "run-retire-wake")
	if err != nil {
		t.Fatalf("ActiveLeaseForRun: %v", err)
	}
	if err := store.FinishExecutionLease(ctx, lease.LeaseID, lease.ExecutionEpoch, string(RunStatusPaused), TaskOutcomeBlocked, ""); err != nil {
		t.Fatalf("FinishExecutionLease: %v", err)
	}
	svc.retireUnaskedInternalWakeWait(store, lease)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.Status != CommitmentStatusClosed || got.CloseReason != "cancelled" {
		t.Fatalf("commitment after retireUnaskedInternalWakeWait = (%s, %s), want (closed, cancelled)", got.Status, got.CloseReason)
	}

	// Failed internal wake (manual_review) without an explicit ask must also
	// retire cleanly instead of lingering as a waiting task.
	cFail, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-retire-wake-fail",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     botID,
		SessionID: wakeSess.ID,
		Title:     "你的 Hub 信箱里有其他 MBot 发来的新消息...",
		Request:   "你的 Hub 信箱里有其他 MBot 发来的新消息...",
	})
	if err != nil {
		t.Fatalf("CreateCommitmentIdempotent fail: %v", err)
	}
	if _, err := store.BeginExecution(ctx, cFail.ID, "run-retire-wake-fail", "maclawsrv", "worker-1", time.Minute); err != nil {
		t.Fatalf("BeginExecution fail: %v", err)
	}
	leaseFail, err := store.ActiveLeaseForRun(ctx, "run-retire-wake-fail")
	if err != nil {
		t.Fatalf("ActiveLeaseForRun fail: %v", err)
	}
	if err := store.FinishExecutionLease(ctx, leaseFail.LeaseID, leaseFail.ExecutionEpoch, string(RunStatusFailed), "", "upstream 402"); err != nil {
		t.Fatalf("FinishExecutionLease fail: %v", err)
	}
	svc.retireUnaskedInternalWakeWait(store, leaseFail)
	gotFail, err := store.GetCommitment(ctx, cFail.ID)
	if err != nil {
		t.Fatalf("GetCommitment fail: %v", err)
	}
	if gotFail.Status != CommitmentStatusClosed || gotFail.CloseReason != "cancelled" {
		t.Fatalf("failed internal wake after retireUnaskedInternalWakeWait = (%s, %s), want (closed, cancelled)", gotFail.Status, gotFail.CloseReason)
	}

	// Machine-recheck fallback for an internal wake must also close instead of
	// falling back to a person wait + reminder.
	cRecheck, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-retire-wake-recheck",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     botID,
		SessionID: wakeSess.ID,
		Title:     "你的 Hub 信箱里有其他 MBot 发来的新消息...",
		Request:   "你的 Hub 信箱里有其他 MBot 发来的新消息...",
	})
	if err != nil {
		t.Fatalf("CreateCommitmentIdempotent recheck: %v", err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE commitments SET status=?,wait_reason=? WHERE id=?", CommitmentStatusWaiting, CommitmentWaitRecheck, cRecheck.ID); err != nil {
		t.Fatalf("park recheck: %v", err)
	}
	if err := svc.FallbackCommitmentToPerson(ctx, cRecheck.ID, "机器连不上"); err != nil {
		t.Fatalf("FallbackCommitmentToPerson: %v", err)
	}
	gotRecheck, err := store.GetCommitment(ctx, cRecheck.ID)
	if err != nil {
		t.Fatalf("GetCommitment recheck: %v", err)
	}
	if gotRecheck.Status != CommitmentStatusClosed || gotRecheck.CloseReason != "cancelled" {
		t.Fatalf("recheck fallback for internal wake = (%s, %s), want (closed, cancelled)", gotRecheck.Status, gotRecheck.CloseReason)
	}
}
