package guiapp

import (
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
)

const scheduledRecoveryTestOwner = "scheduled_task"

func scheduledRecoveryTestHistory() []agent.ConversationEntry {
	return []agent.ConversationEntry{
		{Role: "user", Content: "每10分钟汇报一下任务状态。"},
	}
}

func scheduledRecoveryTestCheckpoint() agent.InFlightCheckpoint {
	return agent.InFlightCheckpoint{Sequence: 1, LastToolName: "task", SideEffectState: "none"}
}

// A scheduled trigger is autonomous: an app-exit slot left by a previous
// shutdown can never be answered, and its presence makes the first pre-tool
// checkpoint of every later trigger fail with recovery_checkpoint_failed. The
// preflight must retire it so the schedule can run again.
func TestScheduledOwnerPreflightRetiresStaleRecoveryState(t *testing.T) {
	h := newShutdownSnapshotHandler(t)
	owner := scheduledRecoveryTestOwner

	h.memory.ReplaceInFlightWithUnfinishedSlot(owner, &agent.UnfinishedTaskSlot{
		SlotID:   "shutdown-1796728558790",
		UserID:   owner,
		Status:   agent.UnfinishedTaskSlotStatusInterrupted,
		Source:   agent.UnfinishedTaskSlotSourceAppExit,
		LastTask: "每10分钟汇报一下任务状态。",
	})
	// Queued recovery slots are retired with the visible one.
	h.memory.UpsertUnfinishedSlot(owner, &agent.UnfinishedTaskSlot{
		SlotID: "inflight-recovery-1796676827566",
		UserID: owner,
		Status: agent.UnfinishedTaskSlotStatusInterrupted,
		Source: agent.UnfinishedTaskSlotSourceInFlightRecovery,
	})
	if err := h.memory.PersistInFlightCheckpoint(owner, scheduledRecoveryTestHistory(), "每10分钟汇报一下任务状态。", "", "run-new", scheduledRecoveryTestCheckpoint()); !errors.Is(err, agent.ErrInFlightCheckpointRunConflict) {
		t.Fatalf("pending slot did not refuse a fresh checkpoint: %v", err)
	}

	msg := IMUserMessage{
		UserID:       owner,
		Platform:     "scheduler",
		Text:         "[自动执行定时任务] 每10分钟汇报一下任务状态。",
		IsBackground: true,
	}
	trimmed := msg.Text
	preflight := h.prepareIMMessagePreflight(&msg, &trimmed)
	if preflight.UnfinishedSlot != nil {
		t.Fatalf("preflight still sees a recovery slot: %#v", preflight.UnfinishedSlot)
	}
	if slot := h.memory.GetUnfinishedSlot(owner); slot != nil {
		t.Fatalf("scheduled owner still has a recovery slot: %#v", slot)
	}
	if err := h.memory.PersistInFlightCheckpoint(owner, scheduledRecoveryTestHistory(), "每10分钟汇报一下任务状态。", "", "run-new", scheduledRecoveryTestCheckpoint()); err != nil {
		t.Fatalf("fresh checkpoint after retirement: %v", err)
	}
}

// A hard kill leaves the in-flight marker behind instead of a slot. It blocks
// the same first checkpoint and is retired the same way.
func TestScheduledOwnerStaleInFlightMarkerIsRetired(t *testing.T) {
	h := newShutdownSnapshotHandler(t)
	owner := scheduledRecoveryTestOwner

	if err := h.memory.PersistInFlightCheckpoint(owner, scheduledRecoveryTestHistory(), "每10分钟汇报一下任务状态。", "", "run-old", scheduledRecoveryTestCheckpoint()); err != nil {
		t.Fatalf("seed marker: %v", err)
	}
	if err := h.memory.PersistInFlightCheckpoint(owner, scheduledRecoveryTestHistory(), "每10分钟汇报一下任务状态。", "", "run-new", scheduledRecoveryTestCheckpoint()); !errors.Is(err, agent.ErrInFlightCheckpointRunConflict) {
		t.Fatalf("stale marker did not refuse a fresh checkpoint: %v", err)
	}

	msg := IMUserMessage{
		UserID:       owner,
		Platform:     "scheduler",
		Text:         "[自动执行定时任务] 每10分钟汇报一下任务状态。",
		IsBackground: true,
	}
	trimmed := msg.Text
	_ = h.prepareIMMessagePreflight(&msg, &trimmed)

	if err := h.memory.PersistInFlightCheckpoint(owner, scheduledRecoveryTestHistory(), "每10分钟汇报一下任务状态。", "", "run-new", scheduledRecoveryTestCheckpoint()); err != nil {
		t.Fatalf("fresh checkpoint after retirement: %v", err)
	}
}

// Interactive owners still own the resume/dismiss decision; retirement must
// not touch their slot.
func TestScheduledOwnerRetirementLeavesInteractiveRecoverySlot(t *testing.T) {
	h := newShutdownSnapshotHandler(t)
	h.memory.UpsertUnfinishedSlot(desktopUserID, &agent.UnfinishedTaskSlot{
		SlotID:   "shutdown-2",
		UserID:   desktopUserID,
		Status:   agent.UnfinishedTaskSlotStatusInterrupted,
		Source:   agent.UnfinishedTaskSlotSourceAppExit,
		LastTask: "整理下载目录里的文件",
	})

	h.retireScheduledOwnerRecoveryState(desktopUserID)

	if slot := h.memory.GetUnfinishedSlot(desktopUserID); slot == nil {
		t.Fatal("interactive recovery slot was retired")
	}
}
