package desktopd

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestMRDPStoreLeasePersistenceAndPortalTokens(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "mrdp.db")
	store, err := OpenMRDPStore(dbPath)
	if err != nil {
		t.Fatalf("OpenMRDPStore: %v", err)
	}
	lm := mrdp.NewLeaseMachine("t1", "alice", "bot-1")
	ev, err := lm.TakeoverHuman("alice", time.Minute, "human_takeover")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertLease(context.Background(), lm.Snapshot(), ev); err != nil {
		t.Fatalf("UpsertLease: %v", err)
	}
	if err := store.PutPortalToken(context.Background(), 1000, "wayland", "tok-xyz"); err != nil {
		t.Fatalf("PutPortalToken: %v", err)
	}
	_ = store.Close()

	// Reopen and verify durability across restarts.
	store2, err := OpenMRDPStore(dbPath)
	if err != nil {
		t.Fatalf("reopen OpenMRDPStore: %v", err)
	}
	defer store2.Close()

	rec, ok, err := store2.GetLease(context.Background(), "t1", "alice", "bot-1")
	if err != nil || !ok || rec.State != mrdp.LeaseHumanTakeover || rec.HolderID != "alice" {
		t.Fatalf("unexpected persisted lease: rec=%+v ok=%v err=%v", rec, ok, err)
	}
	tok, ok, err := store2.GetPortalToken(context.Background(), 1000, "wayland")
	if err != nil || !ok || tok != "tok-xyz" {
		t.Fatalf("unexpected persisted portal token: tok=%q ok=%v err=%v", tok, ok, err)
	}
	if err := store2.StartSession(context.Background(), MRDPSessionRecord{
		SessionID:      "sess-1",
		TenantID:       "t1",
		UserID:         "alice",
		DisplayID:      ":10",
		ClientRole:     mrdp.RoleHuman,
		TransportLayer: "wss_direct",
		VideoCodec:     "h264",
		Width:          1280,
		Height:         720,
	}); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := store2.EndSession(context.Background(), "sess-1", "normal_close"); err != nil {
		t.Fatalf("EndSession: %v", err)
	}
}
