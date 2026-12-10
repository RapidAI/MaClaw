package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A delivery is materialized on the reply that is published. The journal
// commits when the tool returns, so a turn continued after a restart replayed
// the old text and never attached the file: the person received nothing and
// was told the task was only half done (Bot 1, run_a8eac3bb, 2026-12-10).
func TestDesktopDeliverIsMaterializedAfterARestart(t *testing.T) {
	db := openSrvDurableDB(t)
	bindDesktopSteps(db)
	t.Cleanup(func() { bindDesktopSteps(nil) })

	scope := agentruntime.Scope{TenantID: "tenant", UserID: "alice", RunID: "run-resume-deliver"}
	args := map[string]any{"action": "deliver", "name": "北京今日天气报告.txt", "content": "北京今天的天气：晴。"}
	key := desktopSemanticStepKey(scope.RunID, "deliver", args)
	if key == "" {
		t.Fatal("empty semantic key")
	}
	// The first turn delivered the file and the journal committed it. The
	// process then died before that reply was published.
	if _, err := db.SaveDesktopStep(desktopbot.Step{
		RunID: scope.RunID, Number: 14, Tool: "deliver", Key: key,
		Result: "Delivered 北京今日天气报告.txt (21 bytes) on this chat reply.", Done: true,
	}); err != nil {
		t.Fatal(err)
	}

	ctx, slot := withDesktopShotSlot(context.Background())
	ctx = context.WithValue(ctx, desktopDataDirKey{}, t.TempDir())
	text, err := operateDesktop(ctx, scope, args)
	if err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if !strings.Contains(text, "Delivered") {
		t.Fatalf("text=%q", text)
	}
	if len(slot.files) != 1 {
		t.Fatalf("the continued turn must carry the file: files=%d", len(slot.files))
	}
	if slot.files[0].FileName != "北京今日天气报告.txt" {
		t.Fatalf("file=%q", slot.files[0].FileName)
	}
}

// The reply correction must stay honest when the file is already with the
// person: it is not attached here, and it did not stay on the computer.
func TestDesktopAttachClaimCorrectionWhenTheFileAlreadyWentOut(t *testing.T) {
	ctx, slot := withDesktopShotSlot(context.Background())
	noteDesktopPublishedFile(ctx, "北京今日天气报告.pdf")
	msg := &agentservice.Message{Content: "PDF 已经附在这条消息里。"}
	fixed := correctDesktopAttachClaimWithSlot(msg.Content, len(msg.Attachments), slot)
	if !strings.Contains(fixed, "已经随前面一条消息发出去了") {
		t.Fatalf("content=%q", fixed)
	}
	if strings.Contains(fixed, "文件留在电脑上") {
		t.Fatalf("the file is with the person, not on the computer: %q", fixed)
	}
}

// A file that already reached the person must not arrive twice, and the tool
// has to say where it went instead of claiming it is on this message.
func TestDesktopDeliverDoesNotSendTheSameFileTwice(t *testing.T) {
	db := openSrvDurableDB(t)
	bindDesktopSteps(db)
	t.Cleanup(func() { bindDesktopSteps(nil) })

	scope := agentruntime.Scope{TenantID: "tenant", UserID: "alice", RunID: "run-dup-deliver"}
	args := map[string]any{"action": "deliver", "name": "北京今日天气报告.txt", "content": "北京今天的天气：晴。"}

	ctx, slot := withDesktopShotSlot(context.Background())
	ctx = context.WithValue(ctx, desktopDataDirKey{}, t.TempDir())
	if _, err := operateDesktop(ctx, scope, args); err != nil {
		t.Fatal(err)
	}
	if len(slot.files) != 1 {
		t.Fatalf("files=%d", len(slot.files))
	}
	// The reply carrying the file is published: the person has it.
	noteDesktopPublishedDeliveries(&agentservice.Run{ID: scope.RunID}, &agentservice.Message{
		Content:     "报告已经附在这条消息里。",
		Attachments: slot.files,
	})

	ctx2, slot2 := withDesktopShotSlot(context.Background())
	ctx2 = context.WithValue(ctx2, desktopDataDirKey{}, t.TempDir())
	text, err := operateDesktop(ctx2, scope, args)
	if err != nil {
		t.Fatalf("deliver: %v", err)
	}
	if len(slot2.files) != 0 {
		t.Fatalf("the same file must not arrive twice: files=%d", len(slot2.files))
	}
	if !strings.Contains(text, "已经随本轮前面的一条消息发出去了") {
		t.Fatalf("text=%q", text)
	}
}
