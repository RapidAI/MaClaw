package remotecontrol

import (
	"context"
	"testing"
)

func TestDesktopOpsPermissions(t *testing.T) {
	if !allowedOp(OpDesktopFrame) || !allowedOp(OpDesktopInput) || !allowedOp(OpDesktopAudio) {
		t.Fatalf("expected desktop_frame, desktop_input, and desktop_audio to be allowed ops")
	}
	if !permissionAllows(PermView, OpDesktopFrame) || !permissionAllows(PermView, OpDesktopAudio) {
		t.Fatalf("view permission must allow desktop_frame and desktop_audio")
	}
	if permissionAllows(PermView, OpDesktopInput) {
		t.Fatalf("view permission must deny desktop_input")
	}
	if !permissionAllows(PermOperate, OpDesktopFrame) || !permissionAllows(PermOperate, OpDesktopInput) || !permissionAllows(PermOperate, OpDesktopAudio) {
		t.Fatalf("operate permission must allow desktop_frame, desktop_input, and desktop_audio")
	}
}

func TestCrossAccountMultipleTargetMachinesCoexist(t *testing.T) {
	controller, _, _, _ := testService(t)
	ctx := context.Background()

	// Grant 1: controller mac-a -> bob@example.com on target machine mac-b1
	g1, err := controller.InviteFederated(ctx, "tenant-a", "user-a", "mac-a", "bob@example.com", PermOperate, "https://hub-a.example.com", "https://hub-b.example.com", "sec_1111111111111111111111111111")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.AcceptFederated(ctx, g1.ID, "sec_1111111111111111111111111111", "mac-b1", "DESKTOP-B1"); err != nil {
		t.Fatal(err)
	}

	// Grant 2: same controller mac-a -> same bob@example.com on a SECOND target machine mac-b2
	g2, err := controller.InviteFederated(ctx, "tenant-a", "user-a", "mac-a", "bob@example.com", PermView, "https://hub-a.example.com", "https://hub-b.example.com", "sec_2222222222222222222222222222")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.AcceptFederated(ctx, g2.ID, "sec_2222222222222222222222222222", "mac-b2", "DESKTOP-B2"); err != nil {
		t.Fatal(err)
	}

	snap, err := controller.Snapshot(ctx, "tenant-a", "user-a", "mac-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Grants) != 2 {
		t.Fatalf("expected 2 coexisting active grants for different target machines, got %d: %+v", len(snap.Grants), snap.Grants)
	}
	names := map[string]bool{}
	for _, g := range snap.Grants {
		names[g.MachineName] = true
	}
	if !names["DESKTOP-B1"] || !names["DESKTOP-B2"] {
		t.Fatalf("expected both DESKTOP-B1 and DESKTOP-B2, got %+v", snap.Grants)
	}
}
