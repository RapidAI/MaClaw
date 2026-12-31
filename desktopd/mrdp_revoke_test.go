package desktopd

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/mrdp"
)

func TestRevokeMRDPSessionReleasesLease(t *testing.T) {
	store, err := OpenMRDPStore(filepath.Join(t.TempDir(), "revoke.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	gw, err := NewMRDPWebRTCGateway("127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer gw.Close()

	svc := &Service{
		MRDPLeases: NewMRDPLeaseCoordinator(store),
		MRDPWebRTC: gw,
	}
	ctx := context.Background()
	if _, err := svc.MRDPLeases.TakeoverHuman(ctx, "t1", "alice", "bot-1", "alice", time.Minute, "takeover"); err != nil {
		t.Fatal(err)
	}
	rec, err := svc.RevokeMRDPSession(ctx, "t1", "alice", "bot-1", "sess-missing-ok", "admin")
	if err != nil || rec.State != mrdp.LeaseIdle {
		t.Fatalf("expected idle after revoke, got rec=%+v err=%v", rec, err)
	}
}
