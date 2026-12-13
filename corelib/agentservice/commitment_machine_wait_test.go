package agentservice

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// A duty that is blocked on a machine condition must wait for the machine,
// not for the person's words: a machine can come back on its own, and a
// person cannot wake it by typing (2026-12-13: the Mac mini training sat
// on 「waiting for your answer」 while the machine it needed came back).
func TestMachineConditionParksTheDutyOnItsOwnCheck(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	lease := WorkerLease{LeaseID: "lease_machine", CommitmentID: c.ID, RunID: "run_machine", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:         "run_machine",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusPaused,
		Metadata: map[string]string{
			TaskOutcomeKey:             TaskOutcomeBlocked,
			"outcome_blocker":          "person_machine",
			CommitmentMachineTargetKey: "192.168.1.155:22",
		},
	}
	svc.parkMachineConditionCommitment(store, lease, run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.WaitReason != CommitmentWaitRecheck {
		t.Fatalf("wait reason = %q, want %q: the duty waits for the machine, not for the person's words", got.WaitReason, CommitmentWaitRecheck)
	}
	if got.NextAction != "waiting for the machine to come back" {
		t.Fatalf("next action = %q", got.NextAction)
	}
	if !strings.Contains(got.OpenQuestion, "我会自己复查") {
		t.Fatalf("open question = %q, want the card to say the duty checks itself", got.OpenQuestion)
	}
	var checks int
	if err := store.db.QueryRow("SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason=?", c.ID, CommitmentBlockerRecheckReason).Scan(&checks); err != nil {
		t.Fatalf("count wakeups: %v", err)
	}
	if checks != 1 {
		t.Fatalf("planned checks = %d, want 1: the duty checks itself", checks)
	}
	// The check has to know which machine to ask about: without the
	// address it can only ask whether the person's computer is there.
	var payload string
	if err := store.db.QueryRow("SELECT payload_json FROM wakeups WHERE commitment_id=? AND reason=?", c.ID, CommitmentBlockerRecheckReason).Scan(&payload); err != nil {
		t.Fatalf("read the wakeup payload: %v", err)
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(payload), &body); err != nil {
		t.Fatalf("decode the wakeup payload: %v", err)
	}
	if body["target"] != "192.168.1.155:22" {
		t.Fatalf("target = %q, want the machine the duty could not reach", body["target"])
	}
	if body["blocker"] != "person_machine" {
		t.Fatalf("blocker = %q, want the kind the run carried", body["blocker"])
	}
}

// What a finished run carries in outcome_blocker is the KIND the person
// reads, not the failure class the host classified internally. A map keyed
// by class matched nothing in production, so the machine wait never
// happened (2026-12-13).
func TestMachineWaitNeedsTheBlockerKindNotTheClass(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	lease := WorkerLease{LeaseID: "lease_class", CommitmentID: c.ID, RunID: "run_class", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:         "run_class",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusPaused,
		Metadata:   map[string]string{TaskOutcomeKey: TaskOutcomeBlocked, "outcome_blocker": "person_machine_unreachable"},
	}
	svc.parkMachineConditionCommitment(store, lease, run)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("wait reason = %q, want the person wait to stay", got.WaitReason)
	}
}

// The countdown toward asking the person must not restart: a duty that woke
// up, found the machine still away and parked again keeps counting, or it
// checks itself every couple of minutes for as long as the machine is off
// (2026-12-13: the same report pasted into the chat over and over).
func TestMachineCheckCountdownSurvivesAnotherPark(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	park := func(runID string) {
		t.Helper()
		if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=? WHERE id=?", CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
			t.Fatalf("project the run's wait: %v", err)
		}
		lease := WorkerLease{LeaseID: "lease_" + runID, CommitmentID: c.ID, RunID: runID, ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
		run := &Run{
			ID:         runID,
			TenantID:   p.TenantID,
			UserID:     p.UserID,
			InstanceID: inst.ID,
			SessionID:  sess.ID,
			Status:     RunStatusPaused,
			Metadata:   map[string]string{TaskOutcomeKey: TaskOutcomeBlocked, "outcome_blocker": "person_machine"},
		}
		svc.parkMachineConditionCommitment(store, lease, run)
	}

	for i := 1; i <= CommitmentMachineWaitMaxAttempts; i++ {
		park("run_machine_" + strconv.Itoa(i))
	}
	attempts := []string{}
	rows, err := store.db.Query("SELECT payload_json FROM wakeups WHERE commitment_id=? AND reason=? ORDER BY wake_at ASC", c.ID, CommitmentBlockerRecheckReason)
	if err != nil {
		t.Fatalf("read the wakeups: %v", err)
	}
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil {
			t.Fatalf("read a wakeup: %v", err)
		}
		var body map[string]string
		if err := json.Unmarshal([]byte(payload), &body); err != nil {
			t.Fatalf("decode a wakeup: %v", err)
		}
		attempts = append(attempts, body["attempt"])
	}
	rows.Close()
	want := []string{"1", "2", "3", "4"}
	if strings.Join(attempts, ",") != strings.Join(want, ",") {
		t.Fatalf("check numbers = %v, want %v: the countdown must not restart", attempts, want)
	}

	// One park too many: the duty asks the person instead of checking
	// itself for good.
	park("run_machine_last")
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("wait reason = %q, want the person asked after the checks ran out", got.WaitReason)
	}
	var checks int
	if err := store.db.QueryRow("SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason=?", c.ID, CommitmentBlockerRecheckReason).Scan(&checks); err != nil {
		t.Fatalf("count wakeups: %v", err)
	}
	if checks != CommitmentMachineWaitMaxAttempts {
		t.Fatalf("planned checks = %d, want %d", checks, CommitmentMachineWaitMaxAttempts)
	}
}

// A duty parked on a machine condition that stays away for too long asks the
// person: a machine wait that never ends is a duty nobody is watching.
func TestMachineWaitFallsBackToThePerson(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	lease := WorkerLease{LeaseID: "lease_machine", CommitmentID: c.ID, RunID: "run_machine", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:         "run_machine",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusPaused,
		Metadata:   map[string]string{TaskOutcomeKey: TaskOutcomeBlocked, "outcome_blocker": "person_machine"},
	}
	svc.parkMachineConditionCommitment(store, lease, run)
	if err := svc.FallbackCommitmentToPerson(ctx, c.ID, "你确认一下那台机器开着"); err != nil {
		t.Fatalf("FallbackCommitmentToPerson: %v", err)
	}
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("wait reason = %q, want %q", got.WaitReason, CommitmentWaitUserInput)
	}
	if got.OpenQuestion != "你确认一下那台机器开着" {
		t.Fatalf("open question = %q", got.OpenQuestion)
	}
}

// The machine came back: the duty continues on its own, without the person
// typing anything.
func TestMachineWaitContinuesWhenTheMachineIsBack(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	lease := WorkerLease{LeaseID: "lease_machine", CommitmentID: c.ID, RunID: "run_machine", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:         "run_machine",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusPaused,
		Metadata:   map[string]string{TaskOutcomeKey: TaskOutcomeBlocked, "outcome_blocker": "person_machine"},
	}
	svc.parkMachineConditionCommitment(store, lease, run)
	if err := svc.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "刚才那台机器现在能连上了，接着做。"); err != nil {
		t.Fatalf("ResumeCommitmentAfterConditionCleared: %v", err)
	}
	var kind string
	if err := store.db.QueryRow("SELECT payload_json FROM commitment_events WHERE commitment_id=? AND type='recovery_started' ORDER BY rowid DESC LIMIT 1", c.ID).Scan(&kind); err != nil {
		t.Fatalf("read recovery event: %v", err)
	}
	if !strings.Contains(kind, "condition_cleared") {
		t.Fatalf("recovery event = %q, want the machine-cleared kind", kind)
	}
}

// A duty that waits for a person stays a person wait: the machine kinds are
// the only ones that move.
func TestPersonWaitIsNotTurnedIntoAMachineWait(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	lease := WorkerLease{LeaseID: "lease_person", CommitmentID: c.ID, RunID: "run_person", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:         "run_person",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusPaused,
		Metadata:   map[string]string{TaskOutcomeKey: TaskOutcomeBlocked, "outcome_blocker": "login_wall"},
	}
	svc.parkMachineConditionCommitment(store, lease, run)
	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("wait reason = %q, want the person wait to stay", got.WaitReason)
	}
}

// A duty that cannot check itself must not lie on the task list for good:
// a machine wait with no check is a duty nobody wakes, because the waiting
// reminder only covers the waits that wait for a person. The person is asked
// instead.
func TestMachineWaitAsksThePersonWhenTheCheckCannotBeScheduled(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	// The count of checks cannot be read, so scheduling the check fails.
	if _, err := store.db.Exec("DROP TABLE commitment_events"); err != nil {
		t.Fatalf("drop the events table: %v", err)
	}
	lease := WorkerLease{LeaseID: "lease_broken", CommitmentID: c.ID, RunID: "run_broken", ExecutionEpoch: c.ExecutionEpoch, WorkerType: "maclawsrv"}
	run := &Run{
		ID:         "run_broken",
		TenantID:   p.TenantID,
		UserID:     p.UserID,
		InstanceID: inst.ID,
		SessionID:  sess.ID,
		Status:     RunStatusPaused,
		Metadata:   map[string]string{TaskOutcomeKey: TaskOutcomeBlocked, "outcome_blocker": "person_machine"},
	}
	svc.parkMachineConditionCommitment(store, lease, run)

	got, err := store.GetCommitment(ctx, c.ID)
	if err != nil {
		t.Fatalf("GetCommitment: %v", err)
	}
	if got.WaitReason != CommitmentWaitUserInput {
		t.Fatalf("wait reason = %q, want the person asked: a machine wait with no check wakes nobody", got.WaitReason)
	}
}

// The check belongs to the machine wait and to nothing else: a wakeup on any
// other duty would wake a duty that is not waiting for a machine.
func TestMachineCheckIsOnlyScheduledForAMachineWait(t *testing.T) {
	ctx := context.Background()
	store, svc, p, inst, sess := newMachineWaitFixture(t)
	c := createMachineWaitCommitment(t, store, p, sess.ID)

	// The fixture parks the commitment on the person, not on a machine.
	if _, planned, err := svc.ScheduleMachineCheck(ctx, c.ID, "person_machine", inst.ID, "192.168.1.155:22"); err != nil {
		t.Fatalf("ScheduleMachineCheck: %v", err)
	} else if planned {
		t.Fatal("a duty that waits for a person must not get a machine check")
	}
	var checks int
	if err := store.db.QueryRow("SELECT COUNT(1) FROM wakeups WHERE commitment_id=? AND reason=?", c.ID, CommitmentBlockerRecheckReason).Scan(&checks); err != nil {
		t.Fatalf("count wakeups: %v", err)
	}
	if checks != 0 {
		t.Fatalf("planned checks = %d, want 0", checks)
	}
}

func newMachineWaitFixture(t *testing.T) (*SQLiteStore, *Service, Principal, *Instance, *Session) {
	t.Helper()
	ctx := context.Background()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "service.db"))
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	svc, err := NewService(Config{DataRoot: t.TempDir(), TokenSecret: "01234567890123456789012345678901", TokenTTL: time.Hour}, store, &captureExecutor{})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { svc.Close() })
	tenant, err := svc.CreateTenant(ctx, CreateTenantInput{Name: "Tenant"})
	if err != nil {
		t.Fatalf("CreateTenant: %v", err)
	}
	user, err := svc.CreateUser(ctx, CreateUserInput{TenantID: tenant.ID, Name: "User"})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	p := Principal{TenantID: tenant.ID, UserID: user.ID}
	if _, err := svc.UpdateUserConfig(ctx, p, corelib.AppConfig{MaclawLLMUrl: "https://llm.example/v1", MaclawLLMKey: "test-key", MaclawLLMModel: "test-model"}); err != nil {
		t.Fatalf("UpdateUserConfig: %v", err)
	}
	inst, err := svc.CreateInstance(ctx, p, CreateInstanceInput{Name: "Instance"})
	if err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	sess, err := svc.CreateSession(ctx, p, inst.ID, CreateSessionInput{Title: "s"})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return store, svc, p, inst, sess
}

func createMachineWaitCommitment(t *testing.T, store *SQLiteStore, p Principal, sessionID string) Commitment {
	t.Helper()
	c, ok, err := store.CreateCommitmentIdempotent(context.Background(), CreateCommitmentInput{
		MessageID: "msg-machine-wait",
		TenantID:  p.TenantID,
		UserID:    p.UserID,
		BotID:     "bot_machine",
		SessionID: sessionID,
		Title:     "在 Mac mini 上训练",
		Request:   "在 Mac mini 上训练一个模型",
	})
	if err != nil || !ok {
		t.Fatalf("create commitment ok=%v err=%v", ok, err)
	}
	if _, err := store.db.Exec("UPDATE commitments SET status=?,wait_reason=? WHERE id=?", CommitmentStatusWaiting, CommitmentWaitUserInput, c.ID); err != nil {
		t.Fatalf("park the commitment: %v", err)
	}
	return c
}
