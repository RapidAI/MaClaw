package skillmarket

import (
	"context"
	"sync"
	"testing"
	"time"
)

type capturingSyncRecorder struct {
	mu    sync.Mutex
	snaps []*Snapshot
	ch    chan *Snapshot
}

func newCapturingSyncRecorder() *capturingSyncRecorder {
	return &capturingSyncRecorder{ch: make(chan *Snapshot, 32)}
}

func (r *capturingSyncRecorder) AppendSkillMarketSnapshot(_ context.Context, snap *Snapshot) {
	r.mu.Lock()
	r.snaps = append(r.snaps, snap)
	r.mu.Unlock()
	r.ch <- snap
}

func (r *capturingSyncRecorder) wait(t *testing.T) *Snapshot {
	t.Helper()
	select {
	case snap := <-r.ch:
		return snap
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for a delta snapshot emission")
		return nil
	}
}

func (r *capturingSyncRecorder) expectQuiet(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case snap := <-r.ch:
		t.Fatalf("unexpected snapshot emission within %s: %+v", d, snap)
	case <-time.After(d):
	}
}

func TestDumpSnapshotExcludesSessionsAndTokens(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	now := time.Now().UTC()
	if err := st.CreateAuthToken(ctx, &AuthToken{Token: "tok-x", UserID: "u1", TokenType: "activation", ExpiresAt: now.Add(time.Hour), CreatedAt: now}); err != nil {
		t.Fatalf("CreateAuthToken: %v", err)
	}
	if err := st.CreateSession(ctx, &Session{Token: "sess-x", UserID: "u1", Email: "u1@example.com", ExpiresAt: now.Add(time.Hour), CreatedAt: now}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := st.DB().ExecContext(ctx, "INSERT INTO sm_session_revocations (token, expires_at, revoked_at) VALUES ('rev-x', ?, ?)", fmtTime(now.Add(time.Hour)), fmtTime(now)); err != nil {
		t.Fatalf("seed revocation: %v", err)
	}
	if err := st.SetConfig(ctx, "site_name", "MaClaw"); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	snap, err := st.DumpSnapshot(ctx)
	if err != nil {
		t.Fatalf("DumpSnapshot: %v", err)
	}
	if len(snap.Sessions) != 0 || len(snap.AuthTokens) != 0 || len(snap.SessionRevocations) != 0 {
		t.Fatalf("DumpSnapshot included excluded credentials: sessions=%d tokens=%d revocations=%d",
			len(snap.Sessions), len(snap.AuthTokens), len(snap.SessionRevocations))
	}
	if len(snap.Configs) != 1 {
		t.Fatalf("DumpSnapshot configs = %d, want 1", len(snap.Configs))
	}
}

func TestEmitSyncEmitsOnlyChangedRows(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	rec := newCapturingSyncRecorder()
	st.SetSyncRecorder(rec)

	if err := st.SetConfig(ctx, "k1", "v1"); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	first := rec.wait(t)
	if len(first.Configs) != 1 || first.Configs[0].Key != "k1" || first.Configs[0].Value != "v1" {
		t.Fatalf("first delta configs = %+v, want only k1", first.Configs)
	}
	if len(first.Users) != 0 || len(first.Transactions) != 0 || len(first.Ratings) != 0 {
		t.Fatalf("first delta leaked unrelated tables: users=%d tx=%d ratings=%d", len(first.Users), len(first.Transactions), len(first.Ratings))
	}

	// Session/token writes are excluded from snapshots, so they must not emit.
	now := time.Now().UTC()
	if err := st.CreateSession(ctx, &Session{Token: "sess-only", UserID: "u1", Email: "u1@example.com", ExpiresAt: now.Add(time.Hour), CreatedAt: now}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	rec.expectQuiet(t, 700*time.Millisecond)

	if err := st.UpsertRating(ctx, &Rating{SkillID: "s1", Email: "u1@example.com", Score: 1, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("UpsertRating: %v", err)
	}
	second := rec.wait(t)
	if len(second.Ratings) != 1 || len(second.Configs) != 0 {
		t.Fatalf("second delta configs=%d ratings=%d, want only the rating", len(second.Configs), len(second.Ratings))
	}

	deadline := time.Now().Add(2 * time.Second)
	var pending int
	for time.Now().Before(deadline) {
		if err := st.DB().QueryRow("SELECT COUNT(*) FROM sm_ha_changes").Scan(&pending); err != nil {
			t.Fatalf("count journal: %v", err)
		}
		if pending == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if pending != 0 {
		t.Fatalf("change journal still holds %d rows after emission", pending)
	}
}

func TestLoadSnapshotAppliesDeletesAndSuppressesChangeJournal(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)
	if err := st.LoadSnapshot(ctx, &Snapshot{Configs: []AdminConfig{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}}}); err != nil {
		t.Fatalf("seed LoadSnapshot: %v", err)
	}
	var pending int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM sm_ha_changes").Scan(&pending); err != nil {
		t.Fatalf("count journal: %v", err)
	}
	if pending != 0 {
		t.Fatalf("LoadSnapshot recorded %d change-journal rows, want 0 (apply guard)", pending)
	}

	delta := &Snapshot{
		Configs: []AdminConfig{{Key: "a", Value: "9"}},
		Deletes: []SnapshotDelete{{Table: "sm_admin_config", Key: "b"}},
	}
	if err := st.LoadSnapshot(ctx, delta); err != nil {
		t.Fatalf("delta LoadSnapshot: %v", err)
	}
	var value string
	if err := st.DB().QueryRow("SELECT value FROM sm_admin_config WHERE key = 'a'").Scan(&value); err != nil {
		t.Fatalf("read updated config: %v", err)
	}
	if value != "9" {
		t.Fatalf("config a = %q, want 9", value)
	}
	var deleted int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM sm_admin_config WHERE key = 'b'").Scan(&deleted); err != nil {
		t.Fatalf("count deleted config: %v", err)
	}
	if deleted != 0 {
		t.Fatalf("config b still present after delta delete")
	}
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM sm_ha_changes").Scan(&pending); err != nil {
		t.Fatalf("count journal: %v", err)
	}
	if pending != 0 {
		t.Fatalf("delta LoadSnapshot recorded %d change-journal rows, want 0", pending)
	}
}

func TestDeltaSnapshotReplicatesChangedRowsToPeer(t *testing.T) {
	ctx := context.Background()
	origin := newTestStore(t)
	peer := newTestStore(t)
	rec := newCapturingSyncRecorder()
	origin.SetSyncRecorder(rec)

	if err := origin.SetConfig(ctx, "k1", "v1"); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
	delta := rec.wait(t)
	if err := peer.LoadSnapshot(ctx, delta); err != nil {
		t.Fatalf("peer LoadSnapshot: %v", err)
	}
	var value string
	if err := peer.DB().QueryRow("SELECT value FROM sm_admin_config WHERE key = 'k1'").Scan(&value); err != nil {
		t.Fatalf("read replicated config: %v", err)
	}
	if value != "v1" {
		t.Fatalf("replicated config = %q, want v1", value)
	}
}
