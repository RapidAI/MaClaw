package cloudagent

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A restart must not leave the task with nothing but "it did not finish".
// The checkpoint names the steps that passed (they are done and are not
// replayed) and the ones that did not, and it says that write actions are
// never replayed on their own.
func TestARestartedTurnContinuesFromTheStepsThatPassed(t *testing.T) {
	b := testBook(t)
	const taskID = "task_restart"
	if _, _, err := b.Begin("", taskID, "把采集脚本同步到 NAS", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := b.planSave(taskID, &planRecord{
		State:   planStateRunning,
		Request: "把采集脚本同步到 NAS",
		Steps: []planStep{
			{Index: 1, Title: "读取配置", Status: "passed"},
			{Index: 2, Title: "写入结果文件", Status: "passed"},
			{Index: 3, Title: "上传到 NAS", Status: "pending"},
		},
		Revision: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// The server restarts while the turn is running.
	if _, err := b.interrupt(time.Now(), restartNote, time.Time{}); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_t"}}
	rt.recordRecovery(inst)

	note, err := b.recoveryLoad(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(note) == "" {
		t.Fatalf("the interrupted turn left no checkpoint")
	}
	for _, want := range []string{"T1 读取配置", "T2 写入结果文件", "T3 上传到 NAS"} {
		if !strings.Contains(note, want) {
			t.Fatalf("the checkpoint does not mention %q:\n%s", want, note)
		}
	}
	if !strings.Contains(note, "不会重放") {
		t.Fatalf("the checkpoint does not say that the finished steps are done:\n%s", note)
	}
	if !strings.Contains(note, "不要自动重放") {
		t.Fatalf("the checkpoint does not say that write actions are not replayed:\n%s", note)
	}
	// The finished steps are the done part; the unfinished one is what the
	// next turn has to plan again.
	if !strings.Contains(note, "已完成的步骤") || !strings.Contains(note, "还没做完的步骤") {
		t.Fatalf("the checkpoint does not split the steps:\n%s", note)
	}
}

// A turn that had no plan still leaves a checkpoint: the next turn replans
// and does not repeat the write actions on its own.
func TestAnInterruptedTurnWithoutAPlanStillLeavesACheckpoint(t *testing.T) {
	b := testBook(t)
	const taskID = "task_no_plan"
	if _, _, err := b.Begin("", taskID, "看看 NAS 上有什么", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.interrupt(time.Now(), restartNote, time.Time{}); err != nil {
		t.Fatal(err)
	}
	rt := &Runtime{}
	inst := &instance{book: b, meta: Spec{ID: "cag_t"}}
	rt.recordRecovery(inst)

	note, err := b.recoveryLoad(taskID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(note, "重新规划") {
		t.Fatalf("the checkpoint does not ask for a replan:\n%s", note)
	}
	if !strings.Contains(note, "不要自动重放") {
		t.Fatalf("the checkpoint does not say that write actions are not replayed:\n%s", note)
	}
}

// The prompt takes the checkpoint from the turn's context. Building the
// prompt must not wait on the database: a round trip between the turn's
// start beat and the model call lets a slow beat cancel the turn before it
// reaches the model.
func TestTheCheckpointTravelsInTheTurnContext(t *testing.T) {
	ctx := withRecoveryNote(context.Background(), "上一轮因为服务器重启中断。")
	if got := recoveryNoteOf(ctx); got != "上一轮因为服务器重启中断。" {
		t.Fatalf("the note did not travel: %q", got)
	}
	h := &agentHost{turn: ctx}
	if got := h.recoveryNote(); got != "上一轮因为服务器重启中断。" {
		t.Fatalf("the host does not see the note: %q", got)
	}
	if got := (&agentHost{turn: context.Background()}).recoveryNote(); got != "" {
		t.Fatalf("a turn without a checkpoint has one: %q", got)
	}
}

// The checkpoint belongs to the interrupted turn: it is gone once that turn
// is over, so the next request does not read a stale note.
func TestTheCheckpointIsForgottenWhenTheTurnEnds(t *testing.T) {
	b := testBook(t)
	if err := b.recoverySet("task_x", "上一轮因为服务器重启中断。", time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := b.recoveryLoad("task_x")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(got) == "" {
		t.Fatalf("the checkpoint was not kept")
	}
	if err := b.recoveryClear("task_x"); err != nil {
		t.Fatal(err)
	}
	got, _ = b.recoveryLoad("task_x")
	if got != "" {
		t.Fatalf("the checkpoint outlived the turn: %q", got)
	}
}
