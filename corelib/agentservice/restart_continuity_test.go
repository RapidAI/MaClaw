package agentservice

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

// A run that was already continued once and then interrupted again keeps the
// conversation THIS process produced. The old code dropped it here, so the
// next start had to rebuild the task from a checkpoint brief and the person
// lost the conversation.
func TestFinishInterruptedKeepsTheTrajectoryThisProcessProduced(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID,
		Status: RunStatusRunning, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{
			metaRestartCheckpoint: `{"session_id":"s1","instance_id":"i1","resumed":true,"attempts":1}`,
			metaRestartTrajectory: `{"entries":[{"role":"user","content":"the old conversation"}]}`,
		},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	stashRestartTrajectory(run.ID, []agent.ConversationEntry{
		{Role: "user", Content: "keep going"},
		{Role: "tool", Content: "the page now", ToolName: "desktop"},
	}, nil)
	svc.finishInterrupted(&run)
	got, err := svc.store.GetRun(principal.TenantID, principal.UserID, inst.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	traj, ok := loadRestartTrajectory(got.Metadata[metaRestartTrajectory])
	if !ok || len(traj.Entries) != 2 || traj.Entries[1].ToolName != "desktop" {
		t.Fatalf("trajectory %+v", got.Metadata[metaRestartTrajectory])
	}
	if got.Metadata[metaRestartTrajectoryFresh] != "1" {
		t.Fatalf("the fresh marker is missing: %+v", got.Metadata)
	}
	if !strings.Contains(got.Metadata[metaRestartCheckpoint], `"resumed":true`) {
		t.Fatalf("the claim was dropped: %s", got.Metadata[metaRestartCheckpoint])
	}
	if !strings.Contains(got.Metadata[metaRestartCheckpoint], `"running":true`) {
		t.Fatalf("the run was not recorded as running: %s", got.Metadata[metaRestartCheckpoint])
	}
}

// The other half of the rule: a trajectory this process never produced is
// behind the world, so it is dropped instead of being replayed.
func TestFinishInterruptedDropsATrajectoryThisProcessNeverProduced(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID,
		Status: RunStatusRunning, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{
			metaRestartCheckpoint: `{"session_id":"s1","instance_id":"i1","resumed":true,"attempts":1}`,
			metaRestartTrajectory: `{"entries":[{"role":"user","content":"the old conversation"}]}`,
		},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	svc.finishInterrupted(&run)
	got, err := svc.store.GetRun(principal.TenantID, principal.UserID, inst.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(got.Metadata[metaRestartTrajectory]) != "" {
		t.Fatalf("a stale trajectory was kept: %s", got.Metadata[metaRestartTrajectory])
	}
	if got.Metadata[metaRestartTrajectoryFresh] != "" {
		t.Fatalf("a stale trajectory was marked fresh: %+v", got.Metadata)
	}
}

// The restart continues a run that was already continued once, because the
// conversation it holds is the run's own.
func TestAResumedRunContinuesAgainWithItsConversation(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	updated, err := svc.UpdateInstance(context.Background(), principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = *updated
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "continuity"})
	if err != nil {
		t.Fatal(err)
	}
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{
			metaRestartCheckpoint:      `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `","resumed":true,"attempts":1}`,
			metaRestartTrajectory:      `{"entries":[{"role":"user","content":"keep going"},{"role":"tool","content":"the page now","tool_name":"desktop"}]}`,
			metaRestartTrajectoryFresh: "1",
		},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if n := svc.ResumeInterruptedRuns(context.Background()); n != 1 {
		t.Fatalf("resumed %d", n)
	}
	msgs, err := svc.store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var continuation bool
	for _, msg := range msgs {
		if msg.Metadata != nil && msg.Metadata["restart_from"] == run.ID {
			continuation = true
		}
	}
	if !continuation {
		t.Fatalf("no continuation message: %+v", msgs)
	}
	// The fresh marker is spent by the admission: from here on this process
	// owns the trajectory, and a hard kill must not treat it as current.
	got, err := svc.store.GetRun(principal.TenantID, principal.UserID, inst.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Metadata[metaRestartTrajectoryFresh] != "" {
		t.Fatalf("the fresh marker survived the admission: %+v", got.Metadata)
	}
	if !strings.Contains(got.Metadata[metaRestartCheckpoint], `"attempts":2`) {
		t.Fatalf("the attempt counter did not move: %s", got.Metadata[metaRestartCheckpoint])
	}
}

// A claim whose start never ran is still a claim: the task must not be
// started twice.
func TestAClaimWithoutAFreshTrajectoryIsStillRefused(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	updated, err := svc.UpdateInstance(context.Background(), principal, inst.ID, UpdateInstanceInput{Metadata: map[string]string{"hub_bot": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	inst = *updated
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "claimed"})
	if err != nil {
		t.Fatal(err)
	}
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		Status: RunStatusInterrupted, Error: runInterruptedError, StartedAt: time.Now().Add(-time.Minute),
		Metadata: map[string]string{
			metaRestartCheckpoint: `{"session_id":"` + sess.ID + `","instance_id":"` + inst.ID + `","resumed":true,"attempts":1}`,
			metaRestartTrajectory: `{"entries":[{"role":"user","content":"keep going"}]}`,
		},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	if n := svc.ResumeInterruptedRuns(context.Background()); n != 0 {
		t.Fatalf("started a run whose claim was never admitted %d", n)
	}
	got, err := svc.store.GetRun(principal.TenantID, principal.UserID, inst.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != RunStatusFailed {
		t.Fatalf("status %s", got.Status)
	}
}

// One interruption is one sentence. Two paths can end the same run, and the
// person must not read the same line three times.
func TestOneInterruptionWritesOneSentence(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "once"})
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
	svc.endInterrupted(principal, run, restartNoticeStopped)
	msgs, err := svc.store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var stops int
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) {
			stops++
		}
	}
	if stops != 1 {
		t.Fatalf("the sentence was written %d times: %+v", stops, msgs)
	}
}

// A different sentence for the same run is a different event and is not
// swallowed by the dedup.
func TestADifferentStopSentenceIsNotSwallowed(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "two"})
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
	svc.endInterrupted(principal, run, "服务重启后发现上一个操作的结果不确定。")
	msgs, err := svc.store.ListMessages(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	var stops, uncertain int
	for _, msg := range msgs {
		if strings.Contains(msg.Content, restartNoticeStopped) {
			stops++
		}
		if strings.Contains(msg.Content, "结果不确定") {
			uncertain++
		}
	}
	if stops != 1 || uncertain != 1 {
		t.Fatalf("stop=%d uncertain=%d: %+v", stops, uncertain, msgs)
	}
}

// The continuation continues the conversation the interrupt kept, not the
// flattened session tail.
func TestTheContinuationAdoptsTheFreshTrajectory(t *testing.T) {
	svc, principal, inst := setupCaptureAgentService(t, EchoExecutor{})
	defer svc.Close()
	sess, err := svc.CreateSession(context.Background(), principal, inst.ID, CreateSessionInput{Title: "adopt"})
	if err != nil {
		t.Fatal(err)
	}
	original := Message{ID: "msg_task", SessionID: sess.ID, TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, Role: MessageRoleUser, Content: "publish the answer"}
	if err := svc.store.SaveMessage(original); err != nil {
		t.Fatal(err)
	}
	run := Run{
		ID: NewID("run"), TenantID: principal.TenantID, UserID: principal.UserID, InstanceID: inst.ID, SessionID: sess.ID,
		UserMessageID: original.ID, Status: RunStatusInterrupted,
		Metadata: map[string]string{
			metaRestartTrajectory:      `{"entries":[{"role":"user","content":"publish the answer"},{"role":"tool","content":"the page now","tool_name":"desktop"}]}`,
			metaRestartTrajectoryFresh: "1",
		},
	}
	if err := svc.store.SaveRun(run); err != nil {
		t.Fatal(err)
	}
	cb := &coreAgentCallbacks{executor: &CoreAgentExecutor{service: svc}}
	cb.adoptRestartTrajectory(ExecuteRequest{
		Principal: principal,
		Instance:  inst,
		Session:   *sess,
		Message:   Message{ID: "msg_continue", Metadata: map[string]string{"restart_from": run.ID}},
	})
	// The original request is the first message of the session, so the
	// history is the kept conversation and nothing before it.
	if len(cb.history) != 2 {
		t.Fatalf("history len %d %+v", len(cb.history), cb.history)
	}
	if cb.history[0].Content != "publish the answer" || cb.history[1].ToolName != "desktop" {
		t.Fatalf("history %+v", cb.history)
	}
}

// A run that was really executing when the process stopped may be continued
// again from the durable facts, even when it was continued once before. The
// conversation is gone in that case (a SIGKILL took it), but the task is not.
func TestAnAdmittedRunContinuesFromDurableMaterialAfterAnotherRestart(t *testing.T) {
	for _, admitted := range []bool{false, true} {
		t.Run(map[bool]string{false: "claim only", true: "admitted run"}[admitted], func(t *testing.T) {
			executor := &captureExecuteRequestExecutor{requests: make(chan ExecuteRequest, 4)}
			fixture := newRestartDurableFixture(t, "把今天的日程发到邮箱", executor)
			fixture.checkpoint(t)
			checkpoint := `{"session_id":"` + fixture.session.ID + `","instance_id":"` + fixture.instance.ID + `","resumed":true,"attempts":1`
			if admitted {
				checkpoint += `,"running":true`
			}
			checkpoint += `}`
			fixture.run.Metadata = map[string]string{metaRestartCheckpoint: checkpoint}
			if err := fixture.store.SaveRun(fixture.run); err != nil {
				t.Fatal(err)
			}
			n := fixture.svc.ResumeInterruptedRuns(context.Background())
			if admitted {
				if n != 1 {
					t.Fatalf("an admitted run was not continued %d", n)
				}
				select {
				case req := <-executor.requests:
					if !strings.Contains(req.Message.Content, "[任务恢复检查点]") {
						t.Fatalf("the model did not get the recovery brief: %q", req.Message.Content)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("the continuation never reached the executor")
				}
				return
			}
			if n != 0 {
				t.Fatalf("a run that never ran was started again %d", n)
			}
		})
	}
}
