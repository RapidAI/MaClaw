package agentservice

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The "接着做" line must reach the CHAT, not only the session log: the
// session record is a receipt nobody reads, and the chat is the hub's say
// channel. Without the host hook the person sees nothing until the
// continued task finally reports.
func TestTheRestartNoticeIsOfferedToTheChat(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	updated, err := svc.UpdateInstance(context.Background(), principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = *updated
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "notice"})
	if err != nil {
		t.Fatal(err)
	}
	var gotRun, gotText string
	gotAttempt := -1
	svc.RestartNoticeDeliverer = func(_ context.Context, run Run, attempt int, text string) error {
		gotRun, gotText, gotAttempt = run.ID, text, attempt
		return nil
	}
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{
			metaRestartCheckpoint: `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `"}`,
			metaRestartTrajectory: `{"entries":[{"role":"user","content":"keep going"}]}`,
		},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if n := svc.ResumeInterruptedRuns(context.Background()); n != 1 {
		t.Fatalf("resumed %d", n)
	}
	if gotRun != run.ID || gotText != restartNoticeContinue {
		t.Fatalf("the chat was not offered the line: run=%q text=%q", gotRun, gotText)
	}
	if gotAttempt < 1 {
		t.Fatalf("the continuation count was not carried: %d", gotAttempt)
	}
}

// One interruption speaks ONE line. A continuation that is never
// admitted must not leave the chat with a promise ("接着做") the service
// cannot keep: the stop line is the only true sentence then.
func TestARefusedContinuationSpeaksTheStopLineOnly(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	updated, err := svc.UpdateInstance(context.Background(), principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = *updated
	// The session the checkpoint names is gone, so the continuation can
	// never be admitted.
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: "sess_gone",
		Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{
			metaRestartCheckpoint: `{"session_id":"sess_gone","instance_id":"` + inst.ID + `"}`,
			metaRestartTrajectory: `{"entries":[{"role":"user","content":"keep going"}]}`,
		},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	var offered []string
	svc.RestartNoticeDeliverer = func(_ context.Context, _ Run, _ int, text string) error {
		offered = append(offered, text)
		return nil
	}
	svc.ResumeInterruptedRuns(context.Background())
	for _, text := range offered {
		if text == restartNoticeContinue {
			t.Fatalf("the chat was promised a continuation that was never admitted: %q", offered)
		}
	}
	if len(offered) != 1 {
		t.Fatalf("the interruption spoke %d lines: %q", len(offered), offered)
	}
}

// The stop line is the ONLY thing the person hears about an interruption
// that cannot continue: the commitment's own notification is skipped for a
// run that ended because of a restart. Without the host hook here the person
// would read nothing at all.
func TestTheStopLineIsOfferedToTheChat(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	var offered string
	fixture.svc.RestartNoticeDeliverer = func(_ context.Context, _ Run, _ int, text string) error {
		offered = text
		return nil
	}
	fixture.svc.endInterrupted(fixture.principal, fixture.run, restartNoticeStopped)
	msgs, err := fixture.store.ListMessages(fixture.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	var written string
	for _, msg := range msgs {
		if msg.Metadata != nil && msg.Metadata["restart_notice"] == "1" {
			written = msg.Content
		}
	}
	if written == "" {
		t.Fatalf("no restart line was written: %+v", msgs)
	}
	if offered != written {
		t.Fatalf("the chat was offered %q but the session says %q", offered, written)
	}
}

// A duty that is still open must not be announced as lost. The commitment
// keeps a forward edge, so the task is not gone even when this run cannot
// continue.
func TestTheStopLineSaysTheTaskIsNotLostWhenTheCommitmentIsAlive(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	fixture.run.Status = RunStatusInterrupted
	fixture.run.Error = runInterruptedError
	if err := fixture.store.SaveRun(fixture.run); err != nil {
		t.Fatal(err)
	}
	fixture.svc.endInterrupted(fixture.principal, fixture.run, restartNoticeStopped)
	msgs, err := fixture.store.ListMessages(fixture.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kept bool
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) {
			t.Fatalf("a live duty was announced as lost: %q", msg.Content)
		}
		if strings.Contains(msg.Content, restartNoticeKeptGoing) {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("the kept-going line is missing: %+v", msgs)
	}
}

// Without a live duty the old sentence is the honest one: nothing survives
// the restart, so there is nothing to keep going.
func TestTheStopLineStaysFinalWithoutALiveCommitment(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "no duty"})
	if err != nil {
		t.Fatal(err)
	}
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	svc.endInterrupted(principal, run, restartNoticeStopped)
	msgs, err := svc.store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var final bool
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) {
			final = true
		}
	}
	if !final {
		t.Fatalf("the final line is missing: %+v", msgs)
	}
}

// The commitment's own notification must not double the restart line: the
// run speaks for itself, with the resume line or the stop line. The
// decision belongs to the queueing moment, where the run's terminal state
// is still known; at delivery time the resume has already flipped the same
// row to running.
func TestARestartEndedRunDoesNotAlsoProduceACommitmentNotice(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	lease, err := fixture.store.LatestLeaseForRun(context.Background(), fixture.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A duty that is waiting for the worker produces a commitment notice
	// at all, so the fixture is put in that state: otherwise the case
	// below would pass for the wrong reason.
	if _, err := fixture.store.db.ExecContext(context.Background(),
		"UPDATE commitments SET status='waiting', wait_reason='worker_offline' WHERE id=?",
		fixture.commitment.ID); err != nil {
		t.Fatal(err)
	}
	interrupted := fixture.run
	interrupted.Status = RunStatusInterrupted
	interrupted.Error = runInterruptedError
	fixture.svc.queueCommitmentRunNotification(fixture.store, lease, &interrupted)
	if n := fixture.countCommitmentNotices(t); n != 0 {
		t.Fatalf("the interruption produced %d commitment notices", n)
	}
	stopped := fixture.run
	stopped.Status = RunStatusFailed
	stopped.Error = runRestartStoppedError
	fixture.svc.queueCommitmentRunNotification(fixture.store, lease, &stopped)
	if n := fixture.countCommitmentNotices(t); n != 0 {
		t.Fatalf("the stop line produced %d commitment notices", n)
	}
	// A run that ended for another reason still speaks through the
	// commitment's own notice.
	other := fixture.run
	other.Status = RunStatusFailed
	other.Error = "the model gave up"
	fixture.svc.queueCommitmentRunNotification(fixture.store, lease, &other)
	if n := fixture.countCommitmentNotices(t); n != 1 {
		t.Fatalf("a run that did not end in a restart produced %d commitment notices", n)
	}
}

// A row that carries a restart line for a run that already spoke in the
// session is dropped whole: the restart notice is the only line about that
// interruption. The run row cannot answer this (the resume flips it to
// running before the outbox row is read), so the session does.
func TestARestartLineIsNotDeliveredTwice(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	// The session already carries the restart notice for this run.
	if err := fixture.store.SaveMessage(Message{
		ID: NewID("msg"), SessionID: fixture.session.ID, TenantID: fixture.principal.TenantID, UserID: fixture.principal.UserID,
		InstanceID: fixture.instance.ID, Role: MessageRoleAssistant, Content: restartNoticeStopped,
		Metadata:  map[string]string{"restart_notice": "1", "restart_run_id": fixture.run.ID, "restart_attempt": "0"},
		CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if commitmentWaitingWorkerOfflineText != "任务执行中断，服务会尝试恢复；如果仍无法继续，会明确告诉你。" {
		t.Fatalf("the waiting line changed: %q", commitmentWaitingWorkerOfflineText)
	}
	delivered := 0
	fixture.svc.CommitmentNotificationDeliverer = func(_ context.Context, _ NotificationOutbox, _ Commitment, _ string) error {
		delivered++
		return nil
	}
	row := NotificationOutbox{
		ID: "notice:" + fixture.commitment.ID + ":" + fixture.run.ID, CommitmentID: fixture.commitment.ID,
		TenantID: fixture.principal.TenantID, UserID: fixture.principal.UserID, BotID: fixture.instance.ID,
		Kind: "waiting", Body: "任务执行中断，服务会尝试恢复；如果仍无法继续，会明确告诉你。",
		Payload: `{"run_id":"` + fixture.run.ID + `","instance_id":"` + fixture.instance.ID + `"}`,
	}
	if err := fixture.svc.deliverCommitmentNotification(fixture.store, row); err != nil {
		t.Fatal(err)
	}
	if delivered != 0 {
		t.Fatalf("the restart line was delivered %d times", delivered)
	}
	// A row that is not about the interruption still reaches the chat.
	row.ID = "notice:other:" + fixture.run.ID
	row.Body = "任务已完成。"
	if err := fixture.svc.deliverCommitmentNotification(fixture.store, row); err != nil {
		t.Fatal(err)
	}
	if delivered != 1 {
		t.Fatalf("the final result was delivered %d times", delivered)
	}
}

// A duty that waits for the person is alive: the person unblocks it. It must
// not be announced as lost, and the run's own recovery projection parks a
// restart-stopped duty exactly there.
func TestTheStopLineKeepsAliveADutyThatWaitsForThePerson(t *testing.T) {
	fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", EchoExecutor{})
	if _, err := fixture.store.db.ExecContext(context.Background(),
		"UPDATE commitments SET status='waiting', wait_reason='manual_review' WHERE id=?",
		fixture.commitment.ID); err != nil {
		t.Fatal(err)
	}
	fixture.svc.endInterrupted(fixture.principal, fixture.run, restartNoticeStopped)
	msgs, err := fixture.store.ListMessages(fixture.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kept bool
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) {
			t.Fatalf("a duty waiting for the person was announced as lost: %q", msg.Content)
		}
		if strings.Contains(msg.Content, restartNoticeKeptGoing) {
			kept = true
		}
	}
	if !kept {
		t.Fatalf("the kept-going line is missing: %+v", msgs)
	}
}

// A hub that is unreachable for a moment must not swallow the only line the
// person gets about an interruption: the service offers it again, under the
// same key, so a retry cannot become a second bubble.
func TestTheRestartNoticeIsRetried(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	updated, err := svc.UpdateInstance(context.Background(), principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = *updated
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "retry"})
	if err != nil {
		t.Fatal(err)
	}
	offers := make(chan int, 8)
	svc.RestartNoticeDeliverer = func(_ context.Context, _ Run, _ int, _ string) error {
		offers <- 1
		return fmt.Errorf("hub is not reachable")
	}
	run := Run{ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID}
	svc.offerRestartNotice(run, 1, restartNoticeContinue)
	select {
	case <-offers:
	case <-time.After(2 * time.Second):
		t.Fatal("the line was not offered at all")
	}
	select {
	case <-offers:
	case <-time.After(3 * time.Second):
		t.Fatal("the line was not retried")
	}
}

// countCommitmentNotices counts the notification rows a commitment owns.
func (f *restartDurableFixture) countCommitmentNotices(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.store.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM notification_outbox WHERE commitment_id=?`, f.commitment.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSessionEndsWithRestartNoticeDeduplicatesConsecutiveRestarts(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "dedup"})
	if err != nil {
		t.Fatal(err)
	}
	if svc.sessionEndsWithRestartNotice(sess.ID, restartNoticeContinue) {
		t.Fatal("empty session must not report existing restart notice")
	}
	run := Run{ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID}
	svc.writeRestartNotice(principal, run, 1, restartNoticeContinue)
	// Simulate the synthetic restart_resume user message saved by PostMessageAsync.
	if err := svc.store.SaveMessage(Message{
		ID: NewID("msg"), SessionID: sess.ID, TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID,
		Role: MessageRoleUser, OutputType: "text/plain", Content: restartNoticeContinue,
		Metadata: map[string]string{"restart_resume": "1"}, CreatedAt: svc.now(),
	}); err != nil {
		t.Fatal(err)
	}
	if !svc.sessionEndsWithRestartNotice(sess.ID, restartNoticeContinue) {
		t.Fatal("consecutive restart after synthetic resume message must deduplicate")
	}
	// Once the assistant posts a real progress reply, a later restart should notify again.
	if err := svc.store.SaveMessage(Message{
		ID: NewID("msg"), SessionID: sess.ID, TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID,
		Role: MessageRoleAssistant, OutputType: "text/plain", Content: "构建已完成一半。", CreatedAt: svc.now(),
	}); err != nil {
		t.Fatal(err)
	}
	if svc.sessionEndsWithRestartNotice(sess.ID, restartNoticeContinue) {
		t.Fatal("real assistant reply should allow a future restart notice")
	}
}
