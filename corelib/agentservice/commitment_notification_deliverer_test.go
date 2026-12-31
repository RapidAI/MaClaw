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

func notificationDelivererTestService(t *testing.T) (context.Context, *SQLiteStore, *Service, Principal, *Instance, *Session) {
	t.Helper()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, EchoExecutor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Close() })
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatal(err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatal(err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, store, svc, p, inst, sess
}

func queueRunNotification(t *testing.T, ctx context.Context, store *SQLiteStore, c Commitment, inst *Instance, runID string) NotificationOutbox {
	t.Helper()
	payload := `{"instance_id":"` + inst.ID + `"}`
	if runID != "" {
		payload = `{"instance_id":"` + inst.ID + `","run_id":"` + runID + `"}`
	}
	n, err := store.QueueNotification(ctx, NotificationOutbox{CommitmentID: c.ID, TenantID: c.TenantID, UserID: c.UserID, BotID: c.BotID, Kind: "final", Body: "任务已完成。", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestCommitmentNotificationDelivererCoversInternalTurns(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	var delivered []string
	svc.CommitmentNotificationDeliverer = func(_ context.Context, n NotificationOutbox, _ Commitment, sendToUser string) error {
		delivered = append(delivered, n.ID+"|"+sendToUser)
		return nil
	}

	// A turn admitted through a client carries the client's id; its reply
	// already rides the run delivery path, so nothing out-of-band may go.
	relayedRun, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "帮我做件事", ClientMessageID: "m-gui-1"})
	if err != nil {
		t.Fatal(err)
	}
	relayedC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-relayed", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "relayed", Request: "relayed"})
	if err != nil {
		t.Fatal(err)
	}
	// A hand-queued notice for the relayed run is skipped the same way.
	_ = queueRunNotification(t, ctx, store, relayedC, inst, relayedRun.ID)

	// A commitment wakeup posts its recovery turn with a service-minted id:
	// nobody is waiting on that turn, so the result must go out-of-band.
	internalRun, _, err := svc.PostMessage(ctx, p, inst.ID, sess.ID, PostMessageInput{Content: "继续完成", ClientMessageID: "commitment-answer:cid:wake_1"})
	if err != nil {
		t.Fatal(err)
	}
	internalC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-internal", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "internal", Request: "internal"})
	if err != nil {
		t.Fatal(err)
	}
	nInternal := queueRunNotification(t, ctx, store, internalC, inst, internalRun.ID)

	// A reminder has no run at all — it only exists to speak.
	remindC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-remind", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "remind", Request: "remind"})
	if err != nil {
		t.Fatal(err)
	}
	nRemind := queueRunNotification(t, ctx, store, remindC, inst, "")

	svc.processDueCommitmentNotifications(store)

	// Posting a turn also queues the run's own completion notification, so
	// the due set holds five rows: both PostMessage results plus the three
	// queued above. What must NOT appear is anything pointing at the
	// relayed run — its reply already traveled the client delivery path.
	var third string
	for _, d := range delivered {
		id, _, _ := strings.Cut(d, "|")
		var payload string
		if err := store.db.QueryRow(`SELECT payload_json FROM notification_outbox WHERE id=?`, id).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(payload, relayedRun.ID) {
			t.Fatalf("relayed run %s was offered out-of-band via %s", relayedRun.ID, id)
		}
		switch id {
		case nInternal.ID, nRemind.ID:
		default:
			third = id
		}
	}
	if len(delivered) != 3 || third == "" {
		t.Fatalf("deliveries=%v, want the internal run's notice, %s and %s", delivered, nInternal.ID, nRemind.ID)
	}
	var thirdPayload string
	if err := store.db.QueryRow(`SELECT payload_json FROM notification_outbox WHERE id=?`, third).Scan(&thirdPayload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(thirdPayload, internalRun.ID) {
		t.Fatalf("third delivery %s payload=%s, want the internal run %s", third, thirdPayload, internalRun.ID)
	}
	// Skipping the deliverer is a delivered notification, not a failed one:
	// every row, relayed included, still settles sent.
	rows, err := store.db.Query(`SELECT id,status FROM notification_outbox`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			t.Fatal(err)
		}
		if status != "sent" {
			t.Fatalf("notification %s status=%s", id, status)
		}
	}
}

func TestCommitmentNotificationDelivererErrorRetriesRow(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	calls := 0
	svc.CommitmentNotificationDeliverer = func(_ context.Context, _ NotificationOutbox, _ Commitment, _ string) error {
		calls++
		if calls == 1 {
			return errors.New("hub unreachable")
		}
		return nil
	}
	c, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{MessageID: "msg-retry", TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID, SessionID: sess.ID, Title: "retry", Request: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	n := queueRunNotification(t, ctx, store, c, inst, "")

	svc.processDueCommitmentNotifications(store)
	var status string
	var nextAt int64
	if err := store.db.QueryRow(`SELECT status,next_retry_at FROM notification_outbox WHERE id=?`, n.ID).Scan(&status, &nextAt); err != nil {
		t.Fatal(err)
	}
	if status == "sent" || status == "pending" || nextAt == 0 {
		t.Fatalf("deliverer failure should mark the row failed with a retry, status=%s next_at=%d", status, nextAt)
	}
	// The session receipt was already saved before the deliverer failed;
	// the retry must not write a second one.
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	copies := 0
	for _, msg := range msgs {
		if msg.Metadata["commitment_notification_id"] == n.ID {
			copies++
		}
	}
	if copies != 1 {
		t.Fatalf("receipt copies=%d after failed delivery", copies)
	}

	if _, err := store.db.Exec(`UPDATE notification_outbox SET next_retry_at=0 WHERE id=?`, n.ID); err != nil {
		t.Fatal(err)
	}
	svc.processDueCommitmentNotifications(store)
	if calls != 2 {
		t.Fatalf("deliverer calls=%d, want 2", calls)
	}
	msgs, _ = store.ListMessages(sess.ID)
	copies = 0
	for _, msg := range msgs {
		if msg.Metadata["commitment_notification_id"] == n.ID {
			copies++
		}
	}
	if copies != 1 {
		t.Fatalf("receipt copies=%d after retry", copies)
	}
}

func TestStaleWaitingNotificationsForClosedCommitmentAndConsecutiveDupes(t *testing.T) {
	ctx, store, svc, p, inst, sess := notificationDelivererTestService(t)
	delivered := []string{}
	svc.CommitmentNotificationDeliverer = func(_ context.Context, _ NotificationOutbox, _ Commitment, body string) error {
		delivered = append(delivered, body)
		return nil
	}

	// 1. A closed commitment must drop stale "waiting" outbox rows without
	// writing into as_messages or calling the deliverer, while still delivering
	// an expired_waiting=true timeout-close notice.
	closedC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-closed", TenantID: p.TenantID, UserID: p.UserID, SessionID: sess.ID, BotID: inst.ID,
		Title: "closed task", Request: "closed task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?, wait_reason=? WHERE id=?`, CommitmentStatusClosed, CommitmentWaitNone, closedC.ID); err != nil {
		t.Fatal(err)
	}
	staleN, err := store.QueueNotification(ctx, NotificationOutbox{
		CommitmentID: closedC.ID, TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID,
		Kind: "waiting", Body: "任务需要你确认后再继续。",
		Payload: `{"instance_id":"` + inst.ID + `"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	expiredN, err := store.QueueNotification(ctx, NotificationOutbox{
		CommitmentID: closedC.ID, TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID,
		Kind: "waiting", Body: "这项任务等待超时，已自动关闭。",
		Payload: `{"instance_id":"` + inst.ID + `","expired_waiting":true}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.processDueCommitmentNotifications(store)

	for _, id := range []string{staleN.ID, expiredN.ID} {
		var status string
		if err := store.db.QueryRow(`SELECT status FROM notification_outbox WHERE id=?`, id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "sent" {
			t.Fatalf("notification %s status=%q, want sent", id, status)
		}
	}
	if len(delivered) != 1 || delivered[0] != "这项任务等待超时，已自动关闭。" {
		t.Fatalf("delivered=%v, want only expired_waiting notice", delivered)
	}
	msgs, err := store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, msg := range msgs {
		if msg.Content == "任务需要你确认后再继续。" {
			t.Fatalf("stale waiting notice for closed commitment polluted session: %+v", msg)
		}
	}

	// 2. Even for an active waiting commitment, consecutive identical waiting
	// fallback notifications must not append duplicate bubbles back-to-back.
	sess2, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s2"})
	if err != nil {
		t.Fatal(err)
	}
	waitingC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: "msg-waiting", TenantID: p.TenantID, UserID: p.UserID, SessionID: sess2.ID, BotID: inst.ID,
		Title: "active waiting task", Request: "active waiting task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE commitments SET status=?, wait_reason=? WHERE id=?`, CommitmentStatusWaiting, CommitmentWaitManualReview, waitingC.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := store.QueueNotification(ctx, NotificationOutbox{
			ID:           "notice:dup:" + NewID("run"),
			CommitmentID: waitingC.ID, TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID,
			Kind: "waiting", Body: "任务需要你确认后再继续。",
			Payload: `{"instance_id":"` + inst.ID + `"}`,
		}); err != nil {
			t.Fatal(err)
		}
	}
	svc.processDueCommitmentNotifications(store)
	msgs2, err := store.ListMessages(sess2.ID)
	if err != nil {
		t.Fatal(err)
	}
	dupCount := 0
	for _, msg := range msgs2 {
		if msg.Content == "任务需要你确认后再继续。" {
			dupCount++
		}
	}
	if dupCount != 1 {
		t.Fatalf("consecutive duplicate waiting bubbles = %d, want 1", dupCount)
	}

	// 3. A waiting notification older than 24h (e.g. stuck behind an outbox
	// backlog) must be dropped silently instead of delivering days-old text.
	oldN, err := store.QueueNotification(ctx, NotificationOutbox{
		ID:           "notice:old-waiting:" + NewID("run"),
		CommitmentID: waitingC.ID, TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID,
		Kind: "waiting", Body: "两天前的今天北京天气查到了。",
		Payload: `{"instance_id":"` + inst.ID + `"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE notification_outbox SET created_at=? WHERE id=?`, time.Now().UTC().Add(-48*time.Hour).Unix(), oldN.ID); err != nil {
		t.Fatal(err)
	}
	svc.processDueCommitmentNotifications(store)
	msgs2, _ = store.ListMessages(sess2.ID)
	for _, msg := range msgs2 {
		if msg.Content == "两天前的今天北京天气查到了。" {
			t.Fatalf("stale >24h waiting notice should have been dropped: %+v", msg)
		}
	}
}

func TestCommitmentNotificationDelivererCoversRestartResumedRelayedRun(t *testing.T) {
	ctx := context.Background()
	svc, store, p, inst, sess := setupCommitmentVerificationService(t, &verificationTestExecutor{})
	defer svc.Close()

	var delivered []string
	svc.CommitmentNotificationDeliverer = func(_ context.Context, _ NotificationOutbox, _ Commitment, body string) error {
		delivered = append(delivered, body)
		return nil
	}

	// 1. Fresh relayed GUI turn: Hub is still polling this run, so outbox must
	// NOT double-deliver via CommitmentNotificationDeliverer.
	freshMsg := Message{
		ID: NewID("msg"), SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		Role: MessageRoleUser, Content: "查下载链接",
		Metadata: map[string]string{"client_message_id": "desktop-bot-fresh-1"},
	}
	if err := store.SaveMessage(freshMsg); err != nil {
		t.Fatal(err)
	}
	freshRun := Run{
		ID: NewID("run"), SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		UserMessageID: freshMsg.ID, Status: RunStatusSucceeded,
	}
	if err := store.SaveRun(freshRun); err != nil {
		t.Fatal(err)
	}
	freshC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: freshMsg.ID, TenantID: p.TenantID, UserID: p.UserID, SessionID: sess.ID, BotID: inst.ID,
		Title: "fresh relayed task", Request: "fresh relayed task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if svc.commitmentNotificationNeedsDelivery(freshC, freshRun.ID, inst.ID) {
		t.Fatalf("fresh relayed run should not trigger out-of-band delivery")
	}

	// 2. Restart-resumed relayed GUI turn: the original Hub poll exited when
	// maclawsrv restarted, while the resumed run kept the original UserMessageID
	// ("desktop-bot-..."). Outbox MUST deliver via CommitmentNotificationDeliverer
	// so the reply actually reaches the user's chat.
	resumedMsg := Message{
		ID: NewID("msg"), SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		Role: MessageRoleUser, Content: "用户要钻石迷情 v1.0.1 下载链接",
		Metadata: map[string]string{"client_message_id": "desktop-bot-resumed-1"},
	}
	if err := store.SaveMessage(resumedMsg); err != nil {
		t.Fatal(err)
	}
	resumedRun := Run{
		ID: NewID("run"), SessionID: sess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		UserMessageID: resumedMsg.ID, Status: RunStatusSucceeded,
		Metadata: map[string]string{
			metaRestartCheckpoint: `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `","resumed":true,"attempts":1}`,
		},
	}
	if err := store.SaveRun(resumedRun); err != nil {
		t.Fatal(err)
	}
	resumedC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: resumedMsg.ID, TenantID: p.TenantID, UserID: p.UserID, SessionID: sess.ID, BotID: inst.ID,
		Title: "resumed relayed task", Request: "resumed relayed task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !svc.commitmentNotificationNeedsDelivery(resumedC, resumedRun.ID, inst.ID) {
		t.Fatalf("restart-resumed relayed run MUST require out-of-band delivery")
	}
	if _, err := store.QueueNotification(ctx, NotificationOutbox{
		ID:           "notice:" + resumedC.ID + ":" + resumedRun.ID,
		CommitmentID: resumedC.ID, TenantID: p.TenantID, UserID: p.UserID, BotID: inst.ID,
		Kind: "final", Body: "v1.0.1 产物下载链接：https://github.com/example/repo/actions/runs/1",
		Payload: `{"run_id":"` + resumedRun.ID + `","instance_id":"` + inst.ID + `"}`,
	}); err != nil {
		t.Fatal(err)
	}
	svc.processDueCommitmentNotifications(store)
	if len(delivered) != 1 || !strings.Contains(delivered[0], "https://github.com/example/repo/actions/runs/1") {
		t.Fatalf("expected restart-resumed reply to be delivered out-of-band, got %#v", delivered)
	}

	// 3. A restart-resumed room/delegate/collab session MUST NOT leak into the
	// bot's 1-on-1 DM say channel (room="").
	roomSess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{
		Title:    "room",
		Metadata: map[string]string{"client_session_key": inst.ID + "#xroom-note_1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	roomMsg := Message{
		ID: NewID("msg"), SessionID: roomSess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		Role: MessageRoleUser, Content: "群聊任务",
		Metadata: map[string]string{"client_message_id": "room-msg-1"},
	}
	if err := store.SaveMessage(roomMsg); err != nil {
		t.Fatal(err)
	}
	roomRun := Run{
		ID: NewID("run"), SessionID: roomSess.ID, TenantID: p.TenantID, UserID: p.UserID, InstanceID: inst.ID,
		UserMessageID: roomMsg.ID, Status: RunStatusSucceeded,
		Metadata: map[string]string{
			metaRestartCheckpoint: `{"session_id":"` + roomSess.ID + `","instance_id":"` + inst.ID + `","resumed":true,"attempts":1}`,
		},
	}
	if err := store.SaveRun(roomRun); err != nil {
		t.Fatal(err)
	}
	roomC, _, err := store.CreateCommitmentIdempotent(ctx, CreateCommitmentInput{
		MessageID: roomMsg.ID, TenantID: p.TenantID, UserID: p.UserID, SessionID: roomSess.ID, BotID: inst.ID,
		Title: "room task", Request: "room task",
	})
	if err != nil {
		t.Fatal(err)
	}
	if svc.commitmentNotificationNeedsDelivery(roomC, roomRun.ID, inst.ID) {
		t.Fatalf("restart-resumed #xroom- session must not leak into DM say channel")
	}
}
