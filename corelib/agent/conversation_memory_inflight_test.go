package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

func TestExpireStaleInFlightTaskCreatesRecoverySlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	runID := "loop-1"
	now := time.Now()
	cm.Save(userID, []ConversationEntry{{Role: "user", Content: "check maclaw logs"}})
	cm.SetInFlightTaskForRun(userID, "check maclaw logs", "/project", runID)

	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expected 1 expired in-flight task, got %d", expired)
	}
	if task, _ := cm.ConsumeInFlightTask(userID); task != "" {
		t.Fatalf("expected in-flight task to be cleared, got %q", task)
	}
	slot := cm.GetUnfinishedSlot(userID)
	if slot == nil {
		t.Fatal("expected stale in-flight task to create recovery slot")
	}
	if slot.LastTask != "check maclaw logs" {
		t.Fatalf("expected LastTask to be preserved, got %q", slot.LastTask)
	}
	if slot.ProjectPath != "/project" {
		t.Fatalf("expected project path to be preserved, got %q", slot.ProjectPath)
	}
	if slot.Source != "in_flight_lease_expired" {
		t.Fatalf("expected lease-expired source, got %q", slot.Source)
	}
	if slot.EvidenceScopeKey != inFlightRunScopeKey(runID) {
		t.Fatalf("expected slot to be tied to run %q, got %q", runID, slot.EvidenceScopeKey)
	}
	if active := cm.ActiveUnfinishedSlot(userID); active != nil {
		t.Fatalf("expected expired in-flight slot to require explicit resume, got active=%#v", active)
	}
}

func TestExpireReadOnlyInFlightDoesNotAskToSkipTheLookup(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	now := time.Now()
	cm.SetInFlightTaskForRun(userID, "查看进度", "/project", "run-search")
	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.sessions[userID].inFlightLastTool = "tools_search"
	sh.sessions[userID].inFlightSideEffect = "none"
	sh.mu.Unlock()

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	slot := cm.GetUnfinishedSlot(userID)
	if slot == nil || slot.RecoveryMode != "resume_context" {
		t.Fatalf("read-only lease expiry required review: %#v", slot)
	}
	if strings.Contains(slot.ResumePrompt, "avoid repeating") || !strings.Contains(slot.ResumePrompt, "did not change the workspace") {
		t.Fatalf("lease resume prompt treats a read-only lookup as completed work: %q", slot.ResumePrompt)
	}
}

func TestFreshInFlightTaskDoesNotExpire(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	now := time.Now()
	cm.SetInFlightTask(userID, "fresh task", "/project")

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 0 {
		t.Fatalf("expected no expiration, got %d", expired)
	}
	task, projectPath := cm.ConsumeInFlightTask(userID)
	if task != "fresh task" || projectPath != "/project" {
		t.Fatalf("expected fresh in-flight task to remain consumable, got task=%q project=%q", task, projectPath)
	}
}

func TestRefreshInFlightTaskRenewsAfterInterval(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	now := time.Now()
	cm.SetInFlightTask(userID, "long task", "/project")

	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskRenewInterval - time.Second)
	sh.mu.Unlock()

	if !cm.RefreshInFlightTask(userID) {
		t.Fatal("expected refresh to find active in-flight task")
	}
	if expired := cm.ExpireStaleInFlightTasks(now.Add(InFlightTaskLease/2), InFlightTaskLease); expired != 0 {
		t.Fatalf("expected renewed in-flight task to stay active, got %d expirations", expired)
	}
	task, projectPath := cm.ConsumeInFlightTask(userID)
	if task != "long task" || projectPath != "/project" {
		t.Fatalf("expected renewed in-flight task to remain consumable, got task=%q project=%q", task, projectPath)
	}
}

func TestClearInFlightTaskForRunRemovesMatchingExpiredRecoverySlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	runID := "loop-1"
	now := time.Now()
	cm.SetInFlightTaskForRun(userID, "long task", "/project", runID)

	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expected 1 expired in-flight task, got %d", expired)
	}
	cm.ClearInFlightTaskForRun(userID, runID)

	if slot := cm.GetUnfinishedSlot(userID); slot != nil {
		t.Fatalf("expected matching synthetic recovery slot to be cleared, got source=%q", slot.Source)
	}
}

func TestClearInFlightTaskForRunKeepsMismatchedExpiredRecoverySlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	now := time.Now()
	cm.SetInFlightTaskForRun(userID, "long task", "/project", "loop-1")

	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expected 1 expired in-flight task, got %d", expired)
	}
	cm.ClearInFlightTaskForRun(userID, "loop-2")

	if slot := cm.GetUnfinishedSlot(userID); slot == nil {
		t.Fatal("expected mismatched synthetic recovery slot to remain")
	}
}

func TestClearInFlightTaskForRunDoesNotClearMismatchedActiveMarker(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	cm.SetInFlightTaskForRun(userID, "active task", "/project", "loop-1")
	cm.ClearInFlightTaskForRun(userID, "loop-2")

	task, projectPath := cm.ConsumeInFlightTask(userID)
	if task != "active task" || projectPath != "/project" {
		t.Fatalf("expected mismatched run clear to keep active marker, got task=%q project=%q", task, projectPath)
	}
}

func TestClearInFlightTaskForRunDoesNotClearLegacyActiveMarkerForNamedRun(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	cm.SetInFlightTask(userID, "legacy active task", "/project")
	cm.ClearInFlightTaskForRun(userID, "new-loop")

	task, projectPath := cm.ConsumeInFlightTask(userID)
	if task != "legacy active task" || projectPath != "/project" {
		t.Fatalf("expected named run clear to keep legacy active marker, got task=%q project=%q", task, projectPath)
	}
}

func TestClearInFlightTaskForRunKeepsLegacyExpiredRecoverySlotForNamedRun(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	now := time.Now()
	cm.SetInFlightTaskForRun(userID, "legacy task", "/project", "")

	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expected 1 expired in-flight task, got %d", expired)
	}
	cm.ClearInFlightTaskForRun(userID, "new-loop")

	if slot := cm.GetUnfinishedSlot(userID); slot == nil {
		t.Fatal("expected named run clear to keep legacy recovery slot")
	} else if slot.EvidenceScopeKey != "" {
		t.Fatalf("expected legacy recovery slot to have empty scope, got %q", slot.EvidenceScopeKey)
	}
}

func TestLegacyInFlightTaskExpiresOnLoad(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	old := time.Now().Add(-InFlightTaskLease - time.Hour)
	snapshot := memorySnapshot{Sessions: map[string]persistedSession{
		"desktop-user": {
			Entries:             []ConversationEntry{{Role: "user", Content: "legacy task"}},
			LastAccess:          old,
			InFlightTask:        "legacy task",
			InFlightProjectPath: "/project",
		},
	}}
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if err := os.WriteFile(storePath, data, 0o644); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}

	cm := NewPersistentConversationMemory(storePath)
	defer cm.Stop()

	if task, _ := cm.ConsumeInFlightTask("desktop-user"); task != "" {
		t.Fatalf("expected legacy stale in-flight task to be converted, got %q", task)
	}
	slot := cm.GetUnfinishedSlot("desktop-user")
	if slot == nil {
		t.Fatal("expected legacy stale in-flight task to create recovery slot on load")
	}
	if slot.LastTask != "legacy task" {
		t.Fatalf("expected legacy task in recovery slot, got %q", slot.LastTask)
	}
}

func TestPersistentMemoryPromotesFreshCheckpointOnLoad(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	cm.PersistInFlightCheckpoint(
		"desktop-user",
		[]ConversationEntry{
			{Role: "user", Content: "implement recovery"},
			{Role: "assistant", Content: "working", ToolCalls: []map[string]string{{"id": "call-1"}}},
			{Role: "tool", Content: "done", ToolCallID: "call-1", ToolName: "write_file"},
		},
		"implement recovery", "/project", "run-1",
		InFlightCheckpoint{Sequence: 1, LastToolName: "write_file", SideEffectState: "local_committed"},
	)
	cm.Stop()

	reloaded := NewPersistentConversationMemory(storePath)
	defer reloaded.Stop()
	if task, _ := reloaded.ConsumeInFlightTask("desktop-user"); task != "" {
		t.Fatalf("marker remained after startup promotion: %q", task)
	}
	slot := reloaded.GetUnfinishedSlot("desktop-user")
	if slot == nil {
		t.Fatal("expected fresh checkpoint to become a recovery slot immediately")
	}
	if slot.Source != UnfinishedTaskSlotSourceInFlightRecovery || slot.EvidenceScopeKey != inFlightRunScopeKey("run-1") {
		t.Fatalf("unexpected recovery slot: %#v", slot)
	}
	if slot.LastToolName != "write_file" || slot.SideEffectState != "local_committed" || slot.RecoveryMode != "requires_review" {
		t.Fatalf("checkpoint evidence not preserved: %#v", slot)
	}
	if got := reloaded.Load("desktop-user"); len(got) != 3 || got[2].Role != "tool" {
		t.Fatalf("recovery history incomplete: %#v", got)
	}
}

func TestLaterCheckpointKeepsUncertainExternalSend(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发到微信"}}, "发到微信", "/project", "run-1", InFlightCheckpoint{
		Sequence: 1, LastToolName: "im_message", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发到微信"},
		{Role: "assistant", Content: "searching"},
		{Role: "tool", Content: "found", ToolName: "bash"},
	}, "发到微信", "/project", "run-1", InFlightCheckpoint{
		Sequence: 2, LastToolName: "bash", SideEffectState: "local_committed",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "im_message" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("later checkpoint erased the send: %#v", recovered)
	}
	if got := cm.Load(userID); len(got) != 3 || got[2].ToolName != "bash" {
		t.Fatalf("later history was not saved: %#v", got)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "search"}}, "search", "/project", "run-2", InFlightCheckpoint{
		Sequence: 1, LastToolName: "web_search", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "search"}}, "search", "/project", "run-2", InFlightCheckpoint{
		Sequence: 2, LastToolName: "bash", SideEffectState: "local_committed",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "bash" || recovered.SideEffectState != "local_committed" {
		t.Fatalf("non-send checkpoint was frozen: %#v", recovered)
	}
}

func TestKnownMailboxResultRetiresProvisionalExternalLatch(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发邮件"}}, "发邮件", "/project", "run-missing", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: "listed", ToolName: "bash"},
	}, "发邮件", "/project", "run-missing", InFlightCheckpoint{
		Sequence: 2, LastToolName: "bash", SideEffectState: "local_committed",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "mailbox_send" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("missing mailbox result was retired: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send"},
	}, "发邮件", "/project", "run-known", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "mailbox_send" || recovered.SideEffectState != "none" || recovered.RecoveryMode != "resume_context" {
		t.Fatalf("known non-send stayed uncertain: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: "[system unknown] " + mailbox.MsgUncertain, ToolName: "mailbox_send"},
	}, "发邮件", "/project", "run-uncertain", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: "[system unknown] " + mailbox.MsgUncertain, ToolName: "mailbox_send"},
		{Role: "tool", Content: "listed", ToolName: "bash"},
	}, "发邮件", "/project", "run-uncertain", InFlightCheckpoint{
		Sequence: 2, LastToolName: "bash", SideEffectState: "local_committed",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "mailbox_send" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("uncertain mailbox result was retired: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发到微信"},
		{Role: "tool", Content: notConfigured, ToolName: "im_message"},
	}, "发到微信", "/project", "run-im", InFlightCheckpoint{
		Sequence: 1, LastToolName: "im_message", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "im_message" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("im_message latch followed a mailbox sentence: %#v", recovered)
	}
}

func TestKnownMailboxResultLetsLaterCheckpointAdvance(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	entries := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: "[system rejected] " + mailbox.MsgNotConfigured, ToolName: "mailbox_send"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, entries, "发邮件", "/project", "run-known", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	entries = append(entries, ConversationEntry{Role: "tool", Content: "listed", ToolName: "bash"})
	if err := cm.PersistInFlightCheckpoint(userID, entries, "发邮件", "/project", "run-known", InFlightCheckpoint{
		Sequence: 2, LastToolName: "bash", SideEffectState: "local_committed",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "bash" || recovered.SideEffectState != "local_committed" {
		t.Fatalf("known mailbox result kept the provisional latch: %#v", recovered)
	}
}

func TestResolvedMailboxLatchKeepsTheRemainingEffect(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发邮件"}}, "发邮件", "/project", "run-local", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send"},
		{Role: "tool", Content: "ok", ToolName: "bash"},
	}, "发邮件", "/project", "run-local", InFlightCheckpoint{
		Sequence: 2, LastToolName: "bash", SideEffectState: "local_committed",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "bash" || recovered.SideEffectState != "local_committed" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("known mailbox result erased the local edit: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发邮件"}}, "发邮件", "/project", "run-im", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send"},
		{Role: "tool", Content: "sent", ToolName: "im_message"},
	}, "发邮件", "/project", "run-im", InFlightCheckpoint{
		Sequence: 2, LastToolName: "im_message", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "im_message" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("known mailbox result erased the channel send: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发邮件"}}, "发邮件", "/project", "run-none", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send"},
	}, "发邮件", "/project", "run-none", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "mailbox_send" || recovered.SideEffectState != "none" || recovered.RecoveryMode != "resume_context" {
		t.Fatalf("committed known mailbox result stayed uncertain: %#v", recovered)
	}
}

func TestCurrentChannelAttachRetiresProvisionalSendFileLatch(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	attached := currentChannelAttachSentence("selection:chat")
	imSender := "Delivered the bound document through the desktop IM sender (delivery record selection:im). The file is also attached to this reply. This result is the delivery confirmation. Do not generate another document."

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "写推荐信"}}, "分析", "/project", "run-chat", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "写推荐信"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach"},
	}, "分析", "/project", "run-chat", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "send_file" || recovered.SideEffectState != "none" || recovered.RecoveryMode != "resume_context" {
		t.Fatalf("current-channel attach stayed an external send: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "写推荐信"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach"},
	}, "分析", "/project", "run-bash", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "写推荐信"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach"},
		{Role: "tool", Content: "ok", ToolName: "bash"},
	}, "分析", "/project", "run-bash", InFlightCheckpoint{
		Sequence: 2, LastToolName: "bash", SideEffectState: "local_committed",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "bash" || recovered.SideEffectState != "local_committed" {
		t.Fatalf("settled attach stuck the next local edit: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发到微信"}}, "发到微信", "/project", "run-im", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发到微信"},
		{Role: "tool", Content: imSender, ToolName: "send_file", ToolCallID: "call-im"},
	}, "发到微信", "/project", "run-im", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "send_file" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("desktop IM sender was treated as a chat attach: %#v", recovered)
	}

	known := []ConversationEntry{
		{Role: "user", Content: "写推荐信"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-old"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, known, "分析", "/project", "run-old", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-old"); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, known, "分析", "/project", "run-next", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "send_file" || held.SideEffectState != "external_uncertain" || held.RecoveryMode != "requires_review" {
		t.Fatalf("an older chat attach retired the next unreported send_file: %#v", held)
	}
}

func TestConsumedGrantDenialRetiresOnlyAPairedCurrentChannelAttach(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	attached := currentChannelAttachSentence("selection:chat")
	denial := RetiredSelectionSuccessDenial("send_file")
	loopDenial := consumedGrantToolCallDeniedMessage("invoke_send_file")
	imSender := "Delivered the bound document through the desktop IM sender (delivery record selection:im). The file is also attached to this reply. This result is the delivery confirmation. Do not generate another document."

	withCommit := []ConversationEntry{
		{Role: "user", Content: "把合成后文件发我"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, withCommit, "把合成后文件发我", "/project", "run-chat", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	withDenial := append(append([]ConversationEntry{}, withCommit...), ConversationEntry{
		Role: "tool", Content: denial, ToolName: "send_file", ToolCallID: "call-replay",
	})
	if err := cm.PersistInFlightCheckpoint(userID, withDenial, "把合成后文件发我", "/project", "run-chat", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "send_file" || recovered.SideEffectState != "none" || recovered.RecoveryMode != "resume_context" {
		t.Fatalf("replay denial re-latched the chat attach: %#v", recovered)
	}

	loopEntries := append(append([]ConversationEntry{}, withCommit...), ConversationEntry{
		Role: "tool", Content: loopDenial, ToolName: "send_file", ToolCallID: "call-loop",
	})
	if err := cm.PersistInFlightCheckpoint(userID, withCommit, "把合成后文件发我", "/project", "run-loop", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, loopEntries, "把合成后文件发我", "/project", "run-loop", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.SideEffectState != "none" || recovered.RecoveryMode != "resume_context" {
		t.Fatalf("loop denial re-latched the chat attach: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发到微信"}}, "发到微信", "/project", "run-bare", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发到微信"},
		{Role: "tool", Content: denial, ToolName: "send_file", ToolCallID: "call-only"},
	}, "发到微信", "/project", "run-bare", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("a denial with no commit retired the latch: %#v", recovered)
	}

	both := []ConversationEntry{
		{Role: "user", Content: "同时投递"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach-new"},
		{Role: "tool", Content: imSender, ToolName: "send_file", ToolCallID: "call-im-new"},
		{Role: "tool", Content: denial, ToolName: "send_file", ToolCallID: "call-replay-new"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "同时投递"}}, "同时投递", "/project", "run-both", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, both, "同时投递", "/project", "run-both", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("a denial cleared a new IM sender: %#v", recovered)
	}

	quoted := []ConversationEntry{
		{Role: "user", Content: "把合成后文件发我"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach-q"},
		{Role: "tool", Content: denial + " Tell the user it failed.", ToolName: "send_file", ToolCallID: "call-quote"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, quoted[:2], "把合成后文件发我", "/project", "run-quote", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, quoted, "把合成后文件发我", "/project", "run-quote", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("a quoted denial retired the latch: %#v", recovered)
	}

	if !SendFileConsumedGrantDenial(denial) || !SendFileConsumedGrantDenial(loopDenial) {
		t.Fatal("the host denial sentences were not recognized")
	}
	if SendFileConsumedGrantDenial(denial+" extra") || SendFileConsumedGrantDenial(imSender) || SendFileConsumedGrantDenial(attached) {
		t.Fatal("a non-denial counted as the consumed-grant refusal")
	}
}

func TestOlderExternalSendFileDoesNotBlockCurrentChannelAttach(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	attached := currentChannelAttachSentence("selection:chat")
	imSender := "Delivered the bound document through the desktop IM sender (delivery record selection:im). The file is also attached to this reply. This result is the delivery confirmation. Do not generate another document."
	older := []ConversationEntry{
		{Role: "user", Content: "发到微信"},
		{Role: "tool", Content: imSender, ToolName: "send_file", ToolCallID: "call-im"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, older, "发到微信", "/project", "run-im", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-im"); err != nil {
		t.Fatal(err)
	}

	if err := cm.PersistInFlightCheckpoint(userID, older, "分析", "/project", "run-next", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	withAttach := append(append([]ConversationEntry{}, older...), ConversationEntry{
		Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach",
	})
	if err := cm.PersistInFlightCheckpoint(userID, withAttach, "分析", "/project", "run-next", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "send_file" || recovered.SideEffectState != "none" || recovered.RecoveryMode != "resume_context" {
		t.Fatalf("older IM sender kept the new chat attach uncertain: %#v", recovered)
	}

	bothNew := []ConversationEntry{
		{Role: "user", Content: "同时投递"},
		{Role: "tool", Content: imSender, ToolName: "send_file", ToolCallID: "call-im-new"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach-new"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "同时投递"}}, "同时投递", "/project", "run-both", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, bothNew, "同时投递", "/project", "run-both", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "send_file" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("a new IM sender was retired by a chat attach in the same save: %#v", recovered)
	}

	if err := cm.PersistInFlightCheckpoint(userID, older, "发到微信", "/project", "run-drop", InFlightCheckpoint{
		Sequence: 1, LastToolName: "send_file", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	dropped := []ConversationEntry{
		{Role: "user", Content: "分析"},
		{Role: "tool", Content: attached, ToolName: "send_file", ToolCallID: "call-attach-only"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, dropped, "分析", "/project", "run-drop", InFlightCheckpoint{
		Sequence: 2, LastToolName: "send_file", SideEffectState: "none",
	}); err != nil {
		t.Fatal(err)
	}
	recovered = cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "send_file" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("dropping the IM sender retired the latch: %#v", recovered)
	}
}

func TestHistorySaveRestoresOlderMailboxRowsWithoutSettlingTheLatch(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	trimmed := []ConversationEntry{{Role: "user", Content: "这一轮的摘要"}}
	if err := cm.PersistInFlightCheckpoint(userID, trimmed, "发邮件", "/project", "run-second", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	wider := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "old-known"},
		{Role: "tool", Content: `__ASK_USER__{"question":"发送这封邮件？"}`, ToolName: "mailbox_send", ToolCallID: "new-confirm"},
		{Role: "user", Content: "这一轮的摘要"},
	}
	cm.Save(userID, wider)
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "mailbox_send" || held.SideEffectState != "external_uncertain" || held.MailboxUncertainDropped || !held.MailboxResultBaselineSet || held.MailboxResultBaseline != 2 {
		t.Fatalf("restored history settled the latch: %#v", held)
	}
	if MailboxLatchSettled(held.LastToolName, wider, held.MailboxResultBaseline, held.MailboxResultBaselineSet) {
		t.Fatal("restored older mailbox rows settled the unreported send")
	}
	if got := cm.Load(userID); len(got) != len(wider) || got[1].ToolCallID != "old-known" {
		t.Fatalf("wider history was not stored: %#v", got)
	}
}

func TestSecondMailboxSendKeepsProvisionalLatch(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	known := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: "[system rejected] " + mailbox.MsgNotConfigured, ToolName: "mailbox_send"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, known, "发邮件", "/project", "run-first", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-first"); err != nil {
		t.Fatal(err)
	}

	if err := cm.PersistInFlightCheckpoint(userID, known, "发邮件", "/project", "run-second", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "mailbox_send" || held.SideEffectState != "external_uncertain" || !held.MailboxResultBaselineSet || held.MailboxResultBaseline != 1 {
		t.Fatalf("second send pre-tool latch = %#v", held)
	}

	retried := append(append([]ConversationEntry{}, known...), ConversationEntry{
		Role: "tool", Content: "[system rejected] " + mailbox.MsgNotConfigured, ToolName: "mailbox_send",
	})
	if err := cm.PersistInFlightCheckpoint(userID, known, "发邮件", "/project", "run-third", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, retried, "发邮件", "/project", "run-third", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	settled := cm.ConsumeInFlightRecovery(userID)
	if settled.LastToolName != "mailbox_send" || settled.SideEffectState != "none" || settled.RecoveryMode != "resume_context" {
		t.Fatalf("second known result stayed latched: %#v", settled)
	}
}

func TestTrimmedCheckpointRetiresNewKnownMailboxResult(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	full := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "old-known-1"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "old-known-2"},
		{Role: "assistant", Content: "尚未配置"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, full, "发邮件", "/project", "run-first", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-first"); err != nil {
		t.Fatal(err)
	}

	// The next send's pre-tool checkpoint stores a tail that does not share a
	// prefix with the saved branch. saveEntriesLocked replaces the tree. The
	// old rows are still the same calls, so this rewrite is not a new result.
	rewritten := []ConversationEntry{
		{Role: "user", Content: "之前的工作摘要"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "old-known-1"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "old-known-2"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, rewritten, "发邮件", "/project", "run-second", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "mailbox_send" || held.SideEffectState != "external_uncertain" || !held.MailboxResultBaselineSet || held.MailboxResultBaseline != 2 {
		t.Fatalf("trimmed pre-tool latch = %#v", held)
	}

	if err := cm.PersistInFlightCheckpoint(userID, rewritten, "发邮件", "/project", "run-third", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	// The committed tail keeps only the new known result. The branch count
	// falls from 2 to 1. That result is still this call's outcome.
	tail := []ConversationEntry{
		{Role: "user", Content: "这一轮的摘要"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, tail, "发邮件", "/project", "run-third", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	settled := cm.ConsumeInFlightRecovery(userID)
	if settled.LastToolName != "mailbox_send" || settled.SideEffectState != "none" || settled.RecoveryMode != "resume_context" || settled.MailboxResultBaselineSet {
		t.Fatalf("trimmed known result stayed latched: %#v", settled)
	}
	got := cm.Load(userID)
	if len(got) != 2 || got[1].ToolCallID != "new-known" {
		t.Fatalf("trimmed tail was not the active branch: %#v", got)
	}
}

func TestTrimmedCheckpointKeepsDroppedUncertainMailboxResult(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	uncertain := "[system unknown] " + mailbox.MsgUncertain
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: uncertain, ToolName: "mailbox_send", ToolCallID: "old-uncertain"},
	}, "发邮件", "/project", "run-uncertain", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "这一轮的摘要"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	}, "发邮件", "/project", "run-uncertain", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "mailbox_send" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("dropped uncertain mailbox result was retired: %#v", recovered)
	}
}

func TestDroppedUncertainMailboxResultSticksAcrossTheNextKnownSend(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	uncertain := "[system unknown] " + mailbox.MsgUncertain
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	full := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: uncertain, ToolName: "mailbox_send", ToolCallID: "old-uncertain"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, full, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	// The next checkpoint is the trimmed tail. The uncertain row is gone
	// before this call reports.
	tail := []ConversationEntry{{Role: "user", Content: "这一轮的摘要"}}
	if err := cm.PersistInFlightCheckpoint(userID, tail, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	reported := append(tail, ConversationEntry{
		Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known",
	})
	if err := cm.PersistInFlightCheckpoint(userID, reported, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 3, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-mail"); err != nil {
		t.Fatal(err)
	}
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "mailbox_send" || held.SideEffectState != "external_uncertain" || held.RecoveryMode != "requires_review" || !held.MailboxUncertainDropped {
		t.Fatalf("dropped uncertain mailbox result was retired: %#v", held)
	}
}

func TestDroppedMailboxConfirmationLetsTheNextKnownResultRetire(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	confirm := `__ASK_USER__{"question":"发送这封邮件？"}`
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	full := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: confirm, ToolName: "mailbox_send", ToolCallID: "old-confirm"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, full, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	tail := []ConversationEntry{{Role: "user", Content: "这一轮的摘要"}}
	if err := cm.PersistInFlightCheckpoint(userID, tail, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	sh := cm.shard(userID)
	sh.mu.Lock()
	trimmed := sh.sessions[userID]
	trimmedEffect, trimmedDropped := trimmed.inFlightSideEffect, trimmed.inFlightMailboxUncertainDropped
	sh.mu.Unlock()
	if trimmedEffect != "external_uncertain" || trimmedDropped {
		t.Fatalf("trimmed confirmation stuck the latch: effect=%q dropped=%v", trimmedEffect, trimmedDropped)
	}
	reported := append(tail, ConversationEntry{
		Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known",
	})
	if err := cm.PersistInFlightCheckpoint(userID, reported, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 3, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	sh.mu.Lock()
	settled := sh.sessions[userID]
	gotTool, gotEffect, dropped := settled.inFlightLastTool, settled.inFlightSideEffect, settled.inFlightMailboxUncertainDropped
	sh.mu.Unlock()
	if gotTool != "mailbox_send" || gotEffect != "none" || dropped {
		t.Fatalf("known result after a trimmed confirmation = tool=%q effect=%q dropped=%v", gotTool, gotEffect, dropped)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-mail"); err != nil {
		t.Fatal(err)
	}
	if held := cm.ConsumeInFlightRecovery(userID); held.Task != "" || held.LastToolName != "" || held.MailboxUncertainDropped {
		t.Fatalf("completion left the marker: %#v", held)
	}
}

func TestTrimmedConfirmationAndKnownResultRetireTogether(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	confirm := `__ASK_USER__{"question":"发送这封邮件？"}`
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: confirm, ToolName: "mailbox_send", ToolCallID: "old-confirm"},
	}, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	// One save drops the card and records this call's known refusal. The
	// baseline must not keep that refusal as an already-seen result.
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "这一轮的摘要"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	}, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	settled := cm.ConsumeInFlightRecovery(userID)
	if settled.LastToolName != "mailbox_send" || settled.SideEffectState != "none" || settled.RecoveryMode != "resume_context" || settled.MailboxUncertainDropped || settled.MailboxResultBaselineSet {
		t.Fatalf("confirmation dropped beside a known result stayed latched: %#v", settled)
	}
}

func TestKnownResultRetiresWhileConfirmationStaysOnTheBranch(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	confirm := `__ASK_USER__{"question":"发送这封邮件？"}`
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	card := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: confirm, ToolName: "mailbox_send", ToolCallID: "old-confirm"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, card, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	sh := cm.shard(userID)
	sh.mu.Lock()
	opened := sh.sessions[userID]
	openedEffect := opened.inFlightSideEffect
	sh.mu.Unlock()
	if openedEffect != "external_uncertain" {
		t.Fatalf("confirmation-only history retired the latch: %q", openedEffect)
	}
	kept := append(append([]ConversationEntry{}, card...), ConversationEntry{
		Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known",
	})
	if err := cm.PersistInFlightCheckpoint(userID, kept, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	settled := cm.ConsumeInFlightRecovery(userID)
	if settled.LastToolName != "mailbox_send" || settled.SideEffectState != "none" || settled.RecoveryMode != "resume_context" || settled.MailboxUncertainDropped || settled.MailboxResultBaselineSet {
		t.Fatalf("known result beside a visible confirmation stayed latched: %#v", settled)
	}
}

func TestNewConfirmationDoesNotRetireTheCurrentSend(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	known := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "old-known"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, known, "发邮件", "/project", "run-first", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-first"); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, known, "发邮件", "/project", "run-second", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	withCard := append(append([]ConversationEntry{}, known...), ConversationEntry{
		Role: "tool", Content: `__ASK_USER__{"question":"发送这封邮件？"}`, ToolName: "mailbox_send", ToolCallID: "new-confirm",
	})
	if err := cm.PersistInFlightCheckpoint(userID, withCard, "发邮件", "/project", "run-second", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "mailbox_send" || held.SideEffectState != "external_uncertain" || held.RecoveryMode != "requires_review" || held.MailboxUncertainDropped || !held.MailboxResultBaselineSet || held.MailboxResultBaseline != 2 {
		t.Fatalf("new confirmation retired the current send: %#v", held)
	}
}

func TestTrimmedUnrecognizedMailboxResultStaysLatched(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: "天气晴", ToolName: "mailbox_send", ToolCallID: "old-unknown"},
	}, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "这一轮的摘要"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	}, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "mailbox_send" || held.SideEffectState != "external_uncertain" || held.RecoveryMode != "requires_review" || held.MailboxUncertainDropped {
		t.Fatalf("unrecognized mailbox result was retired: %#v", held)
	}
}

func TestSaveAndCompletePreservesDroppedUncertainMailboxSlot(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	const userID = "desktop-user"
	uncertain := "[system unknown] " + mailbox.MsgUncertain
	full := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: uncertain, ToolName: "mailbox_send", ToolCallID: "old-uncertain"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, full, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	tail := []ConversationEntry{{Role: "user", Content: "这一轮的摘要"}}
	if err := cm.PersistInFlightCheckpoint(userID, tail, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	pause := append(tail, ConversationEntry{
		Role: "tool", Content: `__ASK_USER__{"question":"发送这封邮件？"}`, ToolName: "mailbox_send", ToolCallID: "confirm-1",
	})
	if err := cm.SaveAndCompleteInFlightCheckpointForRun(userID, "run-mail", pause); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(storePath)
	defer reloaded.Stop()
	slot := reloaded.GetUnfinishedSlot(userID)
	if slot == nil || !slot.MailboxUncertainDropped || slot.LastToolName != "mailbox_send" || slot.SideEffectState != "external_uncertain" || slot.RecoveryMode != "requires_review" || slot.Source != UnfinishedTaskSlotSourceInFlightRecovery {
		t.Fatalf("dropped uncertain review slot = %#v", slot)
	}
	if slot.EvidenceScopeKey != inFlightRunScopeKey("run-mail") {
		t.Fatalf("scope = %q", slot.EvidenceScopeKey)
	}
	if got := reloaded.ConsumeInFlightRecovery(userID); got.Task != "" {
		t.Fatalf("pause left the in-flight marker: %#v", got)
	}
}

func TestSaveAndCompleteMailboxConfirmationLeavesNoSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "发邮件"}}, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	pause := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: `__ASK_USER__{"question":"发送这封邮件？"}`, ToolName: "mailbox_send", ToolCallID: "confirm-1"},
	}
	if err := cm.SaveAndCompleteInFlightCheckpointForRun(userID, "run-mail", pause); err != nil {
		t.Fatal(err)
	}
	if slot := cm.GetUnfinishedSlot(userID); slot != nil {
		t.Fatalf("confirmation pause opened a review slot: %#v", slot)
	}
	if got := cm.ConsumeInFlightRecovery(userID); got.Task != "" {
		t.Fatalf("confirmation pause left the marker: %#v", got)
	}
}

func TestMixedMailboxResultsKeepProvisionalLatch(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: "[system rejected] " + mailbox.MsgNotConfigured, ToolName: "mailbox_send"},
		{Role: "tool", Content: mailbox.MsgUncertain, ToolName: "mailbox_send"},
	}, "发邮件", "/project", "run-mixed", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	recovered := cm.ConsumeInFlightRecovery(userID)
	if recovered.LastToolName != "mailbox_send" || recovered.SideEffectState != "external_uncertain" || recovered.RecoveryMode != "requires_review" {
		t.Fatalf("mixed mailbox results retired the latch: %#v", recovered)
	}
}

func TestRecoveryModeForSideEffectRequiresReviewUnlessReadOnly(t *testing.T) {
	for _, sideEffect := range []string{"", "local_committed", "external_uncertain", "unknown"} {
		if got := recoveryModeForSideEffect(sideEffect); got != "requires_review" {
			t.Fatalf("recoveryModeForSideEffect(%q) = %q, want requires_review", sideEffect, got)
		}
	}
	if got := recoveryModeForSideEffect("none"); got != "resume_context" {
		t.Fatalf("recoveryModeForSideEffect(none) = %q, want resume_context", got)
	}
}

func TestSaveAndCompleteInFlightCheckpointForRunPersistsPairedInteractiveHistory(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	entries := []ConversationEntry{
		{Role: "user", Content: "need a decision"},
		{Role: "assistant", Content: "", ToolCalls: []map[string]string{{"id": "ask-1"}}},
		{Role: "tool", Content: "Asked user: continue?", ToolCallID: "ask-1", ToolName: "ask_user", ToolOutcome: "paused"},
	}
	if err := cm.PersistInFlightCheckpoint("desktop-user", entries[:1], "need a decision", "/project", "run-1", InFlightCheckpoint{
		Sequence: 1, LastToolName: "ask_user", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatalf("PersistInFlightCheckpoint() error = %v", err)
	}
	if err := cm.SaveAndCompleteInFlightCheckpointForRun("desktop-user", "run-1", entries); err != nil {
		t.Fatalf("SaveAndCompleteInFlightCheckpointForRun() error = %v", err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(storePath)
	defer reloaded.Stop()
	if slot := reloaded.GetUnfinishedSlot("desktop-user"); slot != nil {
		t.Fatalf("interactive pause must not promote a recovery slot: %#v", slot)
	}
	if got := reloaded.Load("desktop-user"); len(got) != len(entries) || got[2].ToolCallID != "ask-1" {
		t.Fatalf("paired interactive history was not persisted: %#v", got)
	}
}

func TestSaveAndCompleteInFlightCheckpointForRunRejectsDifferentRun(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	cm.SetInFlightTaskForRun("user", "active", "/project", "run-owner")
	if err := cm.SaveAndCompleteInFlightCheckpointForRun("user", "run-stale", []ConversationEntry{{Role: "user", Content: "stale"}}); !errors.Is(err, ErrInFlightCheckpointRunConflict) {
		t.Fatalf("SaveAndCompleteInFlightCheckpointForRun() error = %v, want run conflict", err)
	}
	if task, _ := cm.ConsumeInFlightTask("user"); task != "active" {
		t.Fatalf("different run overwrote active marker: %q", task)
	}
}

func TestSaveAndCompleteInFlightCheckpointForRunPreservesPendingRecoverySlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{SlotID: "pending-recovery", Status: UnfinishedTaskSlotStatusInterrupted, LastTask: "prior task"})
	if err := cm.SaveAndCompleteInFlightCheckpointForRun("user", "run-stale", []ConversationEntry{{Role: "user", Content: "stale"}}); !errors.Is(err, ErrInFlightCheckpointRunConflict) {
		t.Fatalf("SaveAndCompleteInFlightCheckpointForRun() error = %v, want pending-slot conflict", err)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot == nil || slot.SlotID != "pending-recovery" {
		t.Fatalf("pending recovery slot was overwritten: %#v", slot)
	}
}

func TestCheckpointFlushFailureRollsBackInMemoryCandidate(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	defer cm.Stop()
	const userID = "desktop-user"
	original := []ConversationEntry{{Role: "user", Content: "durable original"}}
	cm.Save(userID, original)
	if err := cm.FlushNow(); err != nil {
		t.Fatalf("initial FlushNow() error = %v", err)
	}
	blockedPath := filepath.Join(dir, "blocked-store")
	if err := os.Mkdir(blockedPath, 0o755); err != nil {
		t.Fatalf("make blocked store path a directory: %v", err)
	}
	cm.storePath = blockedPath

	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "unsafe candidate"}}, "unsafe candidate", "/project", "run-1", InFlightCheckpoint{Sequence: 1}); err == nil {
		t.Fatal("PersistInFlightCheckpoint() succeeded despite failed disk write")
	}
	if got := cm.Load(userID); len(got) != 1 || got[0].Content != "durable original" {
		t.Fatalf("failed checkpoint leaked into live history: %#v", got)
	}
	if task, _ := cm.ConsumeInFlightTask(userID); task != "" {
		t.Fatalf("failed checkpoint leaked marker: %q", task)
	}
}

func TestInteractiveCheckpointFlushFailureRestoresPriorMarker(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	defer cm.Stop()
	const userID, runID = "desktop-user", "run-1"
	original := []ConversationEntry{{Role: "user", Content: "awaiting tool"}}
	if err := cm.PersistInFlightCheckpoint(userID, original, "awaiting tool", "/project", runID, InFlightCheckpoint{Sequence: 1}); err != nil {
		t.Fatalf("PersistInFlightCheckpoint() error = %v", err)
	}
	blockedPath := filepath.Join(dir, "blocked-store")
	if err := os.Mkdir(blockedPath, 0o755); err != nil {
		t.Fatalf("make blocked store path a directory: %v", err)
	}
	cm.storePath = blockedPath

	paired := append(append([]ConversationEntry(nil), original...), ConversationEntry{Role: "assistant", ToolCalls: []map[string]string{{"id": "ask-1"}}}, ConversationEntry{Role: "tool", Content: "Asked user", ToolCallID: "ask-1", ToolName: "ask_user"})
	if err := cm.SaveAndCompleteInFlightCheckpointForRun(userID, runID, paired); err == nil {
		t.Fatal("SaveAndCompleteInFlightCheckpointForRun() succeeded despite failed disk write")
	}
	if got := cm.Load(userID); len(got) != len(original) || got[0].Content != "awaiting tool" {
		t.Fatalf("failed interactive checkpoint leaked paired history: %#v", got)
	}
	if task, _ := cm.ConsumeInFlightTask(userID); task != "awaiting tool" {
		t.Fatalf("failed interactive checkpoint cleared prior marker: %q", task)
	}
}

func TestCheckpointCompletionFlushFailureRestoresMarker(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	defer cm.Stop()
	const userID, runID = "desktop-user", "run-1"
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{{Role: "user", Content: "finish safely"}}, "finish safely", "/project", runID, InFlightCheckpoint{Sequence: 1}); err != nil {
		t.Fatalf("PersistInFlightCheckpoint() error = %v", err)
	}
	blockedPath := filepath.Join(dir, "blocked-store")
	if err := os.Mkdir(blockedPath, 0o755); err != nil {
		t.Fatalf("make blocked store path a directory: %v", err)
	}
	cm.storePath = blockedPath

	if err := cm.CompleteInFlightCheckpointForRun(userID, runID); err == nil {
		t.Fatal("CompleteInFlightCheckpointForRun() succeeded despite failed disk write")
	}
	if task, _ := cm.ConsumeInFlightTask(userID); task != "finish safely" {
		t.Fatalf("failed completion cleared recoverable marker: %q", task)
	}
}

func TestPromoteCheckpointQueuesExistingPendingSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{SlotID: "existing", Status: UnfinishedTaskSlotStatusInterrupted, LastTask: "older task"})
	cm.SetInFlightTaskForRun("user", "newer task", "/project", "run-2")
	if promoted := cm.PromoteRecoverableCheckpoints(time.Now()); promoted != 1 {
		t.Fatalf("promoted = %d, want 1", promoted)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot == nil || slot.LastTask != "newer task" {
		t.Fatalf("newer recovery slot = %#v", slot)
	}
	slots := cm.UnfinishedSlots()
	if len(slots) != 2 {
		t.Fatalf("recovery slots = %#v, want old and new tasks", slots)
	}
	cm.DismissUnfinishedSlot("user", cm.GetUnfinishedSlot("user").SlotID)
	if slot := cm.GetUnfinishedSlot("user"); slot == nil || slot.SlotID != "existing" {
		t.Fatalf("older pending slot was not restored: %#v", slot)
	}
	if task, _ := cm.ConsumeInFlightTask("user"); task != "" {
		t.Fatalf("marker not cleared after promotion: %q", task)
	}
}

func TestPromoteReadOnlyCheckpointResumesContextWithoutSideEffectReview(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	if err := cm.PersistInFlightCheckpoint(
		"desktop-user",
		[]ConversationEntry{
			{Role: "user", Content: "查看进度"},
			{Role: "tool", Content: "catalog", ToolCallID: "call-1", ToolName: "tools_search"},
		},
		"查看进度", "/project", "run-search",
		InFlightCheckpoint{Sequence: 1, LastToolName: "tools_search", SideEffectState: "none"},
	); err != nil {
		t.Fatalf("PersistInFlightCheckpoint() error = %v", err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(storePath)
	defer reloaded.Stop()
	slot := reloaded.GetUnfinishedSlot("desktop-user")
	if slot == nil {
		t.Fatal("expected read-only checkpoint to become a recovery slot")
	}
	if slot.LastToolName != "tools_search" || slot.SideEffectState != "none" || slot.RecoveryMode != "resume_context" {
		t.Fatalf("read-only checkpoint required review: %#v", slot)
	}
	if !strings.Contains(slot.ResumePrompt, "did not change the workspace") {
		t.Fatalf("resume prompt still treats a read-only checkpoint as a side effect: %q", slot.ResumePrompt)
	}
}

func TestReloadDropsSettledMailboxLatch(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	const userID = "desktop-user"
	confirm := `__ASK_USER__{"question":"发送这封邮件？"}`
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	entries := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: confirm, ToolName: "mailbox_send", ToolCallID: "old-confirm"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	}
	cm := NewPersistentConversationMemory(storePath)
	cm.Save(userID, entries)
	cm.UpsertUnfinishedSlot(userID, &UnfinishedTaskSlot{
		SlotID: "interrupted-mail", UserID: userID, Status: UnfinishedTaskSlotStatusInterrupted,
		LastTask: "发邮件", LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
		RecoveryMode: "requires_review", Source: UnfinishedTaskSlotSourceInFlightRecovery,
	})
	cm.Stop()

	reloaded := NewPersistentConversationMemory(storePath)
	defer reloaded.Stop()
	if slot := reloaded.GetUnfinishedSlot(userID); slot != nil {
		t.Fatalf("settled mailbox slot survived reload: %#v", slot)
	}
	if loaded := reloaded.Load(userID); len(loaded) != len(entries) {
		t.Fatalf("history changed: %#v", loaded)
	}

	markerPath := filepath.Join(dir, "marker.json")
	marker := NewPersistentConversationMemory(markerPath)
	if err := marker.PersistInFlightCheckpoint(userID, entries, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	marker.Stop()
	reloadedMarker := NewPersistentConversationMemory(markerPath)
	defer reloadedMarker.Stop()
	if slot := reloadedMarker.GetUnfinishedSlot(userID); slot != nil {
		t.Fatalf("settled mailbox marker became a slot: %#v", slot)
	}
	if task, _ := reloadedMarker.ConsumeInFlightTask(userID); task != "" {
		t.Fatalf("settled mailbox marker survived reload: %q", task)
	}
}

func TestReloadKeepsUnreportedMailboxLatch(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	known := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "old-known"},
	}
	cm := NewPersistentConversationMemory(storePath)
	if err := cm.PersistInFlightCheckpoint(userID, known, "发邮件", "/project", "run-first", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.CompleteInFlightCheckpointForRun(userID, "run-first"); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, known, "发邮件", "/project", "run-second", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(storePath)
	defer reloaded.Stop()
	slot := reloaded.GetUnfinishedSlot(userID)
	if slot == nil || slot.LastToolName != "mailbox_send" || slot.SideEffectState != "external_uncertain" || slot.RecoveryMode != "requires_review" || !slot.MailboxResultBaselineSet {
		t.Fatalf("unreported second send = %#v", slot)
	}
}

func TestLeaseExpiryDropsSettledMailboxLatch(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	entries := []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: `__ASK_USER__{"question":"发送这封邮件？"}`, ToolName: "mailbox_send", ToolCallID: "old-confirm"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	}
	if err := cm.PersistInFlightCheckpoint(userID, entries, "发邮件", "/project", "run-mail", InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	if slot := cm.GetUnfinishedSlot(userID); slot != nil {
		t.Fatalf("settled mailbox lease opened a slot: %#v", slot)
	}
	if task, _ := cm.ConsumeInFlightTask(userID); task != "" {
		t.Fatalf("settled mailbox marker survived the lease: %q", task)
	}
}

func TestPromoteDropsParkedSettledMailboxSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	cm.Save(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: `__ASK_USER__{"question":"发送这封邮件？"}`, ToolName: "mailbox_send", ToolCallID: "old-confirm"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	})
	cm.UpsertUnfinishedSlot(userID, &UnfinishedTaskSlot{
		SlotID: "dropped-uncertain", UserID: userID, Status: UnfinishedTaskSlotStatusInterrupted,
		LastToolName: "mailbox_send", SideEffectState: "external_uncertain", RecoveryMode: "requires_review",
		Source: UnfinishedTaskSlotSourceInFlightRecovery, MailboxUncertainDropped: true, LastTask: "可能已发出",
	})
	cm.UpsertUnfinishedSlot(userID, &UnfinishedTaskSlot{
		SlotID: "settled-mail", UserID: userID, Status: UnfinishedTaskSlotStatusInterrupted,
		LastToolName: "mailbox_send", SideEffectState: "external_uncertain", RecoveryMode: "requires_review",
		Source: UnfinishedTaskSlotSourceInFlightRecovery, LastTask: "发邮件",
	})
	cm.UpsertUnfinishedSlot(userID, &UnfinishedTaskSlot{
		SlotID: "unreported-mail", UserID: userID, Status: UnfinishedTaskSlotStatusInterrupted,
		LastToolName: "mailbox_send", SideEffectState: "external_uncertain", RecoveryMode: "requires_review",
		Source: UnfinishedTaskSlotSourceInFlightRecovery, LastTask: "再发一次",
		MailboxResultBaseline: 2, MailboxResultBaselineSet: true,
	})
	cm.SetInFlightTaskForRun(userID, "newer task", "/project", "run-new")
	if promoted := cm.PromoteRecoverableCheckpoints(time.Now()); promoted != 1 {
		t.Fatalf("promoted = %d, want the unsettled marker", promoted)
	}
	if slot := cm.GetUnfinishedSlot(userID); slot == nil || slot.LastTask != "newer task" {
		t.Fatalf("current slot = %#v", slot)
	}
	var ids []string
	for _, slot := range cm.UnfinishedSlots() {
		if slot == nil || slot.UserID != userID {
			continue
		}
		ids = append(ids, slot.SlotID)
		if slot.SlotID == "settled-mail" {
			t.Fatalf("parked settled mailbox slot survived: %#v", slot)
		}
	}
	want := map[string]bool{"dropped-uncertain": false, "unreported-mail": false}
	for _, id := range ids {
		if _, ok := want[id]; ok {
			want[id] = true
		}
	}
	for id, found := range want {
		if !found {
			t.Fatalf("slot %s missing from %#v", id, ids)
		}
	}
}

func TestPromoteCheckpointReplacesResolvedSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{SlotID: "completed", Status: UnfinishedTaskSlotStatusCompleted, LastTask: "old task"})
	cm.SetInFlightTaskForRun("user", "new task", "/project", "run-3")
	if promoted := cm.PromoteRecoverableCheckpoints(time.Now()); promoted != 1 {
		t.Fatalf("promoted = %d, want 1 after resolved slot", promoted)
	}
	slot := cm.GetUnfinishedSlot("user")
	if slot == nil || slot.LastTask != "new task" || slot.Source != UnfinishedTaskSlotSourceInFlightRecovery {
		t.Fatalf("resolved slot prevented recovery promotion: %#v", slot)
	}
}

func TestExpireStaleInFlightReplacesResolvedSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID:   "completed-slot",
		Status:   UnfinishedTaskSlotStatusCompleted,
		LastTask: "old task",
	})
	cm.SetInFlightTaskForRun("user", "stalled task", "/project", "run-stalled")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	slot := cm.GetUnfinishedSlot("user")
	if slot == nil || slot.LastTask != "stalled task" || slot.Source != UnfinishedTaskSlotSourceInFlightLeaseExpired {
		t.Fatalf("resolved slot blocked lease-expiry recovery: %#v", slot)
	}
}

func TestExpireStaleInFlightQueuesPendingSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID:   "pending-slot",
		Status:   UnfinishedTaskSlotStatusInterrupted,
		LastTask: "awaiting decision",
	})
	cm.SetInFlightTaskForRun("user", "stalled task", "/project", "run-stalled")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()

	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	slot := cm.GetUnfinishedSlot("user")
	if slot == nil || slot.LastTask != "stalled task" {
		t.Fatalf("stalled recovery slot = %#v", slot)
	}
	cm.DismissUnfinishedSlot("user", slot.SlotID)
	slot = cm.GetUnfinishedSlot("user")
	if slot == nil || slot.SlotID != "pending-slot" || slot.LastTask != "awaiting decision" {
		t.Fatalf("pending slot was lost: %#v", slot)
	}
}

func TestCompleteInFlightCheckpointForRunRetiresSameRunLeaseSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "继续", "/latex", "chat")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	if err := cm.CompleteInFlightCheckpointForRun("user", "chat"); err != nil {
		t.Fatalf("CompleteInFlightCheckpointForRun() error = %v", err)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot != nil {
		t.Fatalf("finished run left its lease slot: %#v", slot)
	}
}

func TestCompleteInFlightCheckpointForRunKeepsOtherRunMarkerWhenRetiringLeaseSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "继续", "/latex", "chat")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	cm.SetInFlightTaskForRun("user", "newer task", "/latex", "run-new")
	if err := cm.CompleteInFlightCheckpointForRun("user", "chat"); err != nil {
		t.Fatalf("CompleteInFlightCheckpointForRun() error = %v", err)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot != nil {
		t.Fatalf("finished run left its lease slot: %#v", slot)
	}
	task, projectPath := cm.ConsumeInFlightTask("user")
	if task != "newer task" || projectPath != "/latex" {
		t.Fatalf("completion cleared a newer run: task=%q project=%q", task, projectPath)
	}
}

func TestPersistInFlightCheckpointSupersedesSameRunLeaseSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "继续", "/latex", "chat")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	err := cm.PersistInFlightCheckpoint(
		"user",
		[]ConversationEntry{{Role: "user", Content: "继续"}},
		"继续", "/latex", "chat",
		InFlightCheckpoint{Sequence: 2, LastToolName: "write_file", SideEffectState: "local_committed"},
	)
	if err != nil {
		t.Fatalf("PersistInFlightCheckpoint() error = %v", err)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot != nil {
		t.Fatalf("live run did not supersede its own lease slot: %#v", slot)
	}
	task, _ := cm.ConsumeInFlightTask("user")
	if task != "继续" {
		t.Fatalf("marker = %q, want the continuing run", task)
	}
}

func TestSameRunCheckpointKeepsDroppedUncertainFromLeaseSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	const userID = "desktop-user"
	const runID = "run-mail"
	uncertain := "[system unknown] " + mailbox.MsgUncertain
	notConfigured := "[system rejected] " + mailbox.MsgNotConfigured
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "发邮件"},
		{Role: "tool", Content: uncertain, ToolName: "mailbox_send", ToolCallID: "old-uncertain"},
	}, "发邮件", "/project", runID, InFlightCheckpoint{
		Sequence: 1, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "这一轮的摘要"},
	}, "发邮件", "/project", runID, InFlightCheckpoint{
		Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	if slot := cm.GetUnfinishedSlot(userID); slot == nil || !slot.MailboxUncertainDropped {
		t.Fatalf("lease slot = %#v", slot)
	}
	if err := cm.PersistInFlightCheckpoint(userID, []ConversationEntry{
		{Role: "user", Content: "这一轮的摘要"},
		{Role: "tool", Content: notConfigured, ToolName: "mailbox_send", ToolCallID: "new-known"},
	}, "发邮件", "/project", runID, InFlightCheckpoint{
		Sequence: 3, LastToolName: "mailbox_send", SideEffectState: "external_uncertain",
	}); err != nil {
		t.Fatal(err)
	}
	if slot := cm.GetUnfinishedSlot(userID); slot != nil {
		t.Fatalf("continuing run left the lease slot: %#v", slot)
	}
	held := cm.ConsumeInFlightRecovery(userID)
	if held.LastToolName != "mailbox_send" || held.SideEffectState != "external_uncertain" || held.RecoveryMode != "requires_review" || !held.MailboxUncertainDropped {
		t.Fatalf("lease slot dropped the uncertain delivery: %#v", held)
	}
}

func TestPersistInFlightCheckpointKeepsExternalSendEvidenceFromLeaseSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "发到微信", "/latex", "run-send")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightLastTool = "im_message"
	sh.sessions["user"].inFlightSideEffect = "external_uncertain"
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	err := cm.PersistInFlightCheckpoint(
		"user",
		[]ConversationEntry{{Role: "user", Content: "发到微信"}},
		"发到微信", "/latex", "run-send",
		InFlightCheckpoint{Sequence: 2, LastToolName: "read_file", SideEffectState: "none"},
	)
	if err != nil {
		t.Fatalf("PersistInFlightCheckpoint() error = %v", err)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot != nil {
		t.Fatalf("continuing run left the lease slot: %#v", slot)
	}
	recovered := cm.ConsumeInFlightRecovery("user")
	if recovered.LastToolName != "im_message" || recovered.SideEffectState != "external_uncertain" {
		t.Fatalf("lease slot evidence was replaced: %#v", recovered)
	}
}

func TestPersistInFlightCheckpointKeepsOtherRunLeaseSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "older task", "/latex", "run-old")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	err := cm.PersistInFlightCheckpoint(
		"user",
		[]ConversationEntry{{Role: "user", Content: "new task"}},
		"new task", "/latex", "run-new",
		InFlightCheckpoint{Sequence: 1, LastToolName: "write_file", SideEffectState: "local_committed"},
	)
	if err == nil {
		t.Fatal("a different run's lease slot must still block a new checkpoint")
	}
	slot := cm.GetUnfinishedSlot("user")
	if slot == nil || slot.LastTask != "older task" {
		t.Fatalf("other run's lease slot = %#v", slot)
	}
	if task, _ := cm.ConsumeInFlightTask("user"); task != "" {
		t.Fatalf("blocked checkpoint still wrote a marker: %q", task)
	}
}

func TestRefreshInFlightTaskForRunDoesNotExtendAnotherRun(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "继续", "/latex", "chat")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskRenewInterval - time.Second)
	sh.mu.Unlock()

	if cm.RefreshInFlightTaskForRun("user", "other-run") {
		t.Fatal("refresh extended a run that does not own the marker")
	}
	if !cm.RefreshInFlightTaskForRun("user", "chat") {
		t.Fatal("refresh missed the owning run")
	}
	if expired := cm.ExpireStaleInFlightTasks(now.Add(InFlightTaskLease/2), InFlightTaskLease); expired != 0 {
		t.Fatalf("renewed run expired: %d", expired)
	}
}

func TestRefreshInFlightTaskForRunDoesNotRewriteStoreForLeaseBump(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "conversation.json")
	cm := NewPersistentConversationMemory(storePath)
	defer cm.Stop()

	cm.SetInFlightTaskForRun("user", "继续", "/latex", "run-1")
	if err := cm.FlushNow(); err != nil {
		t.Fatalf("FlushNow() error = %v", err)
	}
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = time.Now().Add(-InFlightTaskRenewInterval - time.Second)
	sh.mu.Unlock()
	cm.persistStateMu.Lock()
	cm.dirty = false
	cm.persistStateMu.Unlock()

	if !cm.RefreshInFlightTaskForRun("user", "run-1") {
		t.Fatal("refresh missed the owning run")
	}
	cm.persistStateMu.Lock()
	dirty := cm.dirty
	cm.persistStateMu.Unlock()
	if dirty {
		t.Fatal("lease bump scheduled a full conversation rewrite")
	}
}

func TestRefreshInFlightTaskForRunReclaimsSameRunLeaseSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "继续", "/latex", "run-1")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.sessions["user"].inFlightLastTool = "im_message"
	sh.sessions["user"].inFlightSideEffect = "external_uncertain"
	sh.sessions["user"].activeSlotID = "older-bound"
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	if !cm.RefreshInFlightTaskForRun("user", "run-1") {
		t.Fatal("refresh did not reclaim the same run's lease slot")
	}
	sh.mu.Lock()
	activeID := sh.sessions["user"].activeSlotID
	sh.mu.Unlock()
	if activeID != "older-bound" {
		t.Fatalf("reclaim cleared an unrelated binding: %q", activeID)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot != nil {
		t.Fatalf("reclaimed run left its lease slot: %#v", slot)
	}
	recovered := cm.ConsumeInFlightRecovery("user")
	if recovered.Task != "继续" || recovered.ProjectPath != "/latex" || recovered.LastToolName != "im_message" || recovered.SideEffectState != "external_uncertain" {
		t.Fatalf("reclaim dropped checkpoint evidence: %#v", recovered)
	}
}

func TestRefreshInFlightTaskForRunDoesNotReclaimOverAnotherRun(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	now := time.Now()
	cm.SetInFlightTaskForRun("user", "继续", "/latex", "run-1")
	sh := cm.shard("user")
	sh.mu.Lock()
	sh.sessions["user"].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expired = %d, want 1", expired)
	}
	cm.SetInFlightTaskForRun("user", "other task", "/other", "run-2")
	if cm.RefreshInFlightTaskForRun("user", "run-1") {
		t.Fatal("refresh reclaimed a slot while another run owned the marker")
	}
	if slot := cm.GetUnfinishedSlot("user"); slot == nil || slot.EvidenceScopeKey != inFlightRunScopeKey("run-1") {
		t.Fatalf("other run's marker displaced the lease slot: %#v", slot)
	}
	task, projectPath := cm.ConsumeInFlightTask("user")
	if task != "other task" || projectPath != "/other" {
		t.Fatalf("reclaim overwrote the other run: task=%q project=%q", task, projectPath)
	}
}

func TestClearInFlightTaskForRunIgnoresEmptyRunID(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	cm.SetInFlightTaskForRun("user", "active task", "/project", "run-1")
	cm.ClearInFlightTaskForRun("user", " ")
	task, projectPath := cm.ConsumeInFlightTask("user")
	if task != "active task" || projectPath != "/project" {
		t.Fatalf("empty run id cleared the marker: task=%q project=%q", task, projectPath)
	}
}

func TestClearInFlightTaskForRunKeepsUnrelatedActiveSlotID(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	userID := "desktop-user"
	runID := "loop-1"
	now := time.Now()
	cm.SetInFlightTaskForRun(userID, "long task", "/project", runID)
	sh := cm.shard(userID)
	sh.mu.Lock()
	sh.sessions[userID].inFlightSetAt = now.Add(-InFlightTaskLease - time.Second)
	sh.mu.Unlock()
	if expired := cm.ExpireStaleInFlightTasks(now, InFlightTaskLease); expired != 1 {
		t.Fatalf("expected 1 expired in-flight task, got %d", expired)
	}
	sh.mu.Lock()
	sh.sessions[userID].activeSlotID = "older-bound"
	sh.mu.Unlock()
	cm.ClearInFlightTaskForRun(userID, runID)
	sh.mu.Lock()
	activeID := sh.sessions[userID].activeSlotID
	sh.mu.Unlock()
	if activeID != "older-bound" {
		t.Fatalf("clearing the lease slot unbound a different slot: %q", activeID)
	}
	if slot := cm.GetUnfinishedSlot(userID); slot != nil {
		t.Fatalf("expected matching synthetic recovery slot to be cleared, got %#v", slot)
	}
}

func TestCompleteInFlightCheckpointForRunIgnoresEmptyRunID(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	cm.SetInFlightTaskForRun("user", "active task", "/project", "run-1")
	if err := cm.CompleteInFlightCheckpointForRun("user", ""); err != nil {
		t.Fatalf("CompleteInFlightCheckpointForRun() error = %v", err)
	}
	task, projectPath := cm.ConsumeInFlightTask("user")
	if task != "active task" || projectPath != "/project" {
		t.Fatalf("empty run id cleared the marker: task=%q project=%q", task, projectPath)
	}
}

func TestCompleteInFlightCheckpointForRunDoesNotClearNewerRun(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()
	cm.SetInFlightTaskForRun("user", "newer task", "/project", "run-new")
	if err := cm.CompleteInFlightCheckpointForRun("user", "run-old"); err != nil {
		t.Fatalf("CompleteInFlightCheckpointForRun() error = %v", err)
	}
	task, projectPath := cm.ConsumeInFlightTask("user")
	if task != "newer task" || projectPath != "/project" {
		t.Fatalf("old completion cleared newer marker: task=%q project=%q", task, projectPath)
	}
}

func TestPersistInFlightCheckpointDoesNotOverwriteNewerRun(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	cm.SetInFlightTaskForRun("user", "new task", "/new-project", "run-new")
	err := cm.PersistInFlightCheckpoint(
		"user",
		[]ConversationEntry{{Role: "user", Content: "old task"}},
		"old task", "/old-project", "run-old",
		InFlightCheckpoint{Sequence: 1, LastToolName: "write_file", SideEffectState: "local_committed"},
	)
	if !errors.Is(err, ErrInFlightCheckpointRunConflict) {
		t.Fatalf("PersistInFlightCheckpoint() error = %v, want run conflict", err)
	}
	task, projectPath := cm.ConsumeInFlightTask("user")
	if task != "new task" || projectPath != "/new-project" {
		t.Fatalf("old checkpoint overwrote newer marker: task=%q project=%q", task, projectPath)
	}
	if got := cm.Load("user"); len(got) != 0 {
		t.Fatalf("old checkpoint overwrote newer history: %#v", got)
	}
}

func TestReleaseInFlightRunLockLeavesTheSlotAndTheSend(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	owner := "run-1796914426283807800-26b39864"
	history := []ConversationEntry{{Role: "user", Content: "上一轮失败了"}}
	if err := cm.PersistInFlightCheckpoint(
		"user", history, "上一轮失败了", "/project", owner,
		InFlightCheckpoint{Sequence: 4, LastToolName: "tools_search", SideEffectState: "none"},
	); err != nil {
		t.Fatal(err)
	}
	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID:           "interrupted-1796914424070",
		Status:           UnfinishedTaskSlotStatusInterrupted,
		Source:           UnfinishedTaskSlotSourceInFlightLeaseExpired,
		EvidenceScopeKey: inFlightRunScopeKey(owner),
		LastTask:         "上一轮失败了",
	})
	if err := cm.ReleaseInFlightRunLock("user", "run-other"); err != nil {
		t.Fatal(err)
	}
	if got := cm.PeekInFlightRecovery("user"); got.RunID != owner {
		t.Fatalf("another run cleared the lock: %#v", got)
	}
	if err := cm.ReleaseInFlightRunLock("user", owner); err != nil {
		t.Fatal(err)
	}
	if got := cm.PeekInFlightRecovery("user"); got.Task != "" {
		t.Fatalf("run lock stayed: %#v", got)
	}
	if slot := cm.GetUnfinishedSlot("user"); slot == nil || slot.SlotID != "interrupted-1796914424070" {
		t.Fatalf("required-effect release dropped the slot: %#v", slot)
	}

	crash := NewConversationMemory()
	defer crash.Stop()
	if err := crash.PersistInFlightCheckpoint(
		"user", history, "上一轮失败了", "/project", owner,
		InFlightCheckpoint{Sequence: 4, LastToolName: "tools_search", SideEffectState: "none"},
	); err != nil {
		t.Fatal(err)
	}
	released, err := crash.ReleaseHiddenNonSendLock("user")
	if err != nil {
		t.Fatal(err)
	}
	if released != "" {
		t.Fatalf("a crash marker with no slot was cleared: %q", released)
	}
	crash.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID: "completed-slot", Status: UnfinishedTaskSlotStatusCompleted, LastTask: "old",
	})
	if released, err = crash.ReleaseHiddenNonSendLock("user"); err != nil || released != "" {
		t.Fatalf("completed slot hid a crash marker: released=%q err=%v", released, err)
	}
	if got := crash.PeekInFlightRecovery("user"); got.RunID != owner {
		t.Fatalf("crash marker = %#v", got)
	}

	send := NewConversationMemory()
	defer send.Stop()
	if err := send.PersistInFlightCheckpoint(
		"user", history, "把报告发出去", "/project", owner,
		InFlightCheckpoint{Sequence: 2, LastToolName: "mailbox_send", SideEffectState: "external_uncertain"},
	); err != nil {
		t.Fatal(err)
	}
	send.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID: "interrupted-send", Status: UnfinishedTaskSlotStatusInterrupted, LastTask: "把报告发出去",
	})
	released, err = send.ReleaseHiddenNonSendLock("user")
	if err != nil {
		t.Fatal(err)
	}
	if released != "" {
		t.Fatalf("hidden release cleared a send: %q", released)
	}
	if got := send.PeekInFlightRecovery("user"); got.LastToolName != "mailbox_send" {
		t.Fatalf("send lock = %#v", got)
	}
}

func TestPeekInFlightRecoveryLeavesTheMarker(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	if err := cm.PersistInFlightCheckpoint(
		"user",
		[]ConversationEntry{{Role: "user", Content: "上一轮失败了"}},
		"上一轮失败了", "/project", "run-1796914426283807800-26b39864",
		InFlightCheckpoint{Sequence: 4, LastToolName: "tools_search", SideEffectState: "none"},
	); err != nil {
		t.Fatalf("seed marker: %v", err)
	}
	got := cm.PeekInFlightRecovery("user")
	if got.RunID != "run-1796914426283807800-26b39864" || got.LastToolName != "tools_search" {
		t.Fatalf("peek = %#v", got)
	}
	if again := cm.PeekInFlightRecovery("user"); again.RunID != got.RunID {
		t.Fatalf("peek cleared the marker: %#v", again)
	}
}

func TestPersistInFlightCheckpointRequiresRunID(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	err := cm.PersistInFlightCheckpoint(
		"user", []ConversationEntry{{Role: "user", Content: "task"}}, "task", "/project", "",
		InFlightCheckpoint{Sequence: 1},
	)
	if !errors.Is(err, ErrInFlightCheckpointRunConflict) {
		t.Fatalf("PersistInFlightCheckpoint() error = %v, want missing-run conflict", err)
	}
}

func TestPersistInFlightCheckpointDoesNotOverwritePendingSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID:   "pending-recovery",
		Status:   UnfinishedTaskSlotStatusInterrupted,
		LastTask: "recover before starting new work",
	})
	err := cm.PersistInFlightCheckpoint(
		"user",
		[]ConversationEntry{{Role: "user", Content: "new task"}},
		"new task", "/project", "run-new", InFlightCheckpoint{Sequence: 1},
	)
	if !errors.Is(err, ErrInFlightCheckpointRunConflict) {
		t.Fatalf("PersistInFlightCheckpoint() error = %v, want pending-slot conflict", err)
	}
	slot := cm.GetUnfinishedSlot("user")
	if slot == nil || slot.SlotID != "pending-recovery" {
		t.Fatalf("pending slot was overwritten: %#v", slot)
	}
	if got := cm.Load("user"); len(got) != 0 {
		t.Fatalf("checkpoint changed history despite pending slot: %#v", got)
	}
}

func TestNewRecoverySlotIDIsUniqueWithinSameMillisecond(t *testing.T) {
	now := time.UnixMilli(1234)
	first := newRecoverySlotID("inflight-recovery", now)
	second := newRecoverySlotID("inflight-recovery", now)
	if first == second {
		t.Fatalf("same-millisecond recovery IDs collided: %q", first)
	}
}

func TestReplaceInFlightWithUnfinishedSlotReplacesResolvedSlot(t *testing.T) {
	cm := NewConversationMemory()
	defer cm.Stop()

	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID:   "completed-slot",
		Status:   UnfinishedTaskSlotStatusCompleted,
		LastTask: "old task",
	})
	cm.SetInFlightTaskForRun("user", "active task", "/project", "run-4")
	if !cm.ReplaceInFlightWithUnfinishedSlot("user", &UnfinishedTaskSlot{
		SlotID:   "shutdown-slot",
		Status:   UnfinishedTaskSlotStatusInterrupted,
		LastTask: "active task",
	}) {
		t.Fatal("resolved slot must not block a newer shutdown snapshot")
	}
	slot := cm.GetUnfinishedSlot("user")
	if slot == nil || slot.SlotID != "shutdown-slot" || slot.LastTask != "active task" {
		t.Fatalf("replacement slot = %#v", slot)
	}
	if task, _ := cm.ConsumeInFlightTask("user"); task != "" {
		t.Fatalf("marker remained after replacement: %q", task)
	}
}

func TestRecoverySlotsSurviveReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversation.json")
	cm := NewPersistentConversationMemory(path)
	cm.UpsertUnfinishedSlot("user", &UnfinishedTaskSlot{SlotID: "older", Status: UnfinishedTaskSlotStatusInterrupted, LastTask: "older task"})
	cm.SetInFlightTaskForRun("user", "newer task", "/project", "run-new")
	cm.PromoteRecoverableCheckpoints(time.Now())
	if err := cm.FlushNow(); err != nil {
		t.Fatal(err)
	}
	cm.Stop()

	reloaded := NewPersistentConversationMemory(path)
	defer reloaded.Stop()
	if got := len(reloaded.UnfinishedSlots()); got != 2 {
		t.Fatalf("reloaded recovery slot count = %d, want 2", got)
	}
	if slot := reloaded.GetUnfinishedSlot("user"); slot == nil || slot.LastTask != "newer task" {
		t.Fatalf("current recovery slot = %#v", slot)
	}
	if !reloaded.BindUnfinishedSlot("user", "older") {
		t.Fatal("could not bind queued recovery slot")
	}
	if slot := reloaded.ActiveUnfinishedSlot("user"); slot == nil || slot.SlotID != "older" {
		t.Fatalf("bound queued recovery slot = %#v", slot)
	}
}
