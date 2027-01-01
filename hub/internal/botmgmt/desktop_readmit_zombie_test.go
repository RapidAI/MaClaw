package botmgmt

import (
	"context"
	"testing"
	"time"
)

func TestAckDesktopTaskPreventsReadmitZombieDelivery(t *testing.T) {
	ctx := context.Background()
	settings := &memSettings{}
	if err := settings.Set(ctx, storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.mu.Lock()
	svc.ensureDesktopHydrated("tenant-a")
	if svc.desktopAdmits == nil {
		svc.desktopAdmits = map[string]*desktopAdmitState{}
	}
	key := desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_old_1")
	svc.desktopAdmits[key] = &desktopAdmitState{
		done:         true,
		finished:     svc.now().Add(-time.Second),
		status:       "succeeded",
		userID:       "alice",
		botID:        "bot_alice",
		runID:        "run_old_1",
		mediaFetched: true,
		reply:        Reply{Text: "done once", SendToUser: "done once"},
	}
	svc.mu.Unlock()

	if err := svc.AckDesktopTask(ctx, "tenant-a", "alice", "bot_alice", "run_old_1"); err != nil {
		t.Fatalf("AckDesktopTask: %v", err)
	}

	// Simulate readmitDesktopRun settling the already-acked run again for a
	// stale client polling GET /runs/run_old_1.
	suppress := svc.desktopServerRunKnown("tenant-a", "alice", "run_old_1")
	if !suppress {
		t.Fatalf("expected AckDesktopTask to record durable claim tombstone for run_old_1")
	}
	reply, done, err := svc.settleAdmittedDesktopRunWithOptions("tenant-a", "alice", "bot_alice", "run_old_1", "", suppress, func() (Reply, error) {
		return Reply{Text: "done once", SendToUser: "done once"}, nil
	})
	if err != nil || !done || reply.Text != "done once" {
		t.Fatalf("settleAdmittedDesktopRunWithOptions: reply=%#v done=%v err=%v", reply, done, err)
	}

	pending, err := svc.PendingDesktopDeliveries(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatalf("PendingDesktopDeliveries: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected no zombie pending delivery after ack+readmit, got %#v", pending)
	}
}

func TestReadmitAndReconcileSkipHubStartedInternalTurns(t *testing.T) {
	ctx := context.Background()
	settings := &memSettings{}
	if err := settings.Set(ctx, storageKey("tenant-a"), botViewRecordJSON(t)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)

	// 1) claimUnadmittedDesktopRun must skip xroom-/xwake-/xdel-/xcollab- turns.
	row := desktopServerRunRow{
		ID:        "run_room_1",
		SessionID: "bot_alice#xroom-note_1",
		Status:    "paused",
		StartedAt: svc.now().Add(-time.Minute),
		Metadata: map[string]string{
			"bot_id":            "bot_alice",
			"client_message_id": "xroom-note_1",
		},
	}
	view := desktopRunView{
		ID:       "run_room_1",
		Status:   "paused",
		Metadata: row.Metadata,
	}
	view.Message.Content = "已通知同事：远程桌面要关机"
	svc.claimUnadmittedDesktopRun("tenant-a", "alice", "bot_alice", "inst_alice", row, view)

	// 2) readmit path settling an xroom- run must mark delivered=true and keep
	// clientMessageID so PendingDesktopDeliveries never leaks it into 1:1 DM.
	cmid := desktopServerRunClientMessageID(view.Message.Metadata, view.Metadata)
	if cmid != "xroom-note_1" || !hubStartedTurn(cmid) {
		t.Fatalf("expected hubStartedTurn for %q", cmid)
	}
	_, done, err := svc.settleAdmittedDesktopRunWithOptions("tenant-a", "alice", "bot_alice", "run_room_2", cmid, true, func() (Reply, error) {
		return Reply{Text: "group reply", SendToUser: "group reply"}, nil
	})
	if err != nil || !done {
		t.Fatalf("settleAdmittedDesktopRunWithOptions: done=%v err=%v", done, err)
	}

	pending, err := svc.PendingDesktopDeliveries(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatalf("PendingDesktopDeliveries: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("expected hub-started xroom turns to never appear in 1:1 pending deliveries, got %#v", pending)
	}
}
