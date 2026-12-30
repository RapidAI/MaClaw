package cdc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/cluster/blob"
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

type testOffloader struct {
	drv *blob.LocalFSDriver
}

func (o *testOffloader) PutOffload(ns string, data []byte) ([32]byte, error) {
	return o.drv.PutBytes(context.Background(), ns, data)
}
func (o *testOffloader) GetOffload(ns string, h [32]byte) ([]byte, error) {
	return o.drv.GetBytes(context.Background(), ns, h)
}

func openTestProvider(t *testing.T, path string) *sqlitex.Provider {
	t.Helper()
	p, err := sqlitex.NewProvider(sqlitex.Config{
		DSN:                 path,
		WAL:                 true,
		BusyTimeoutMS:       5000,
		MaxWriteOpenConns:   1,
		MaxWriteIdleConns:   1,
		MaxReadOpenConns:    4,
		MaxReadIdleConns:    2,
		DisableCheckpointer: true,
	})
	if err != nil {
		t.Fatalf("open provider %s: %v", path, err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func initTestBusinessSchema(t *testing.T, db *sql.DB, includeV2Col bool) {
	t.Helper()
	userCols := `id TEXT PRIMARY KEY, tenant_id TEXT NOT NULL, email TEXT NOT NULL, display_name TEXT NOT NULL DEFAULT '', last_seen_at INTEGER NOT NULL DEFAULT 0`
	if includeV2Col {
		userCols += `, preferred_lang TEXT NOT NULL DEFAULT 'zh'`
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (` + userCols + `, UNIQUE(tenant_id, email))`,
		`CREATE TABLE IF NOT EXISTS system_settings (key TEXT PRIMARY KEY, value_text TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS user_usage_daily (tenant_id TEXT NOT NULL, user_email TEXT NOT NULL, day TEXT NOT NULL, input_tokens INTEGER NOT NULL DEFAULT 0, output_tokens INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (tenant_id, user_email, day))`,
		`CREATE TABLE IF NOT EXISTS card_store_orders (seq INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id TEXT NOT NULL, order_no TEXT NOT NULL, amount_cents INTEGER NOT NULL DEFAULT 0, UNIQUE(tenant_id, order_no))`,
		`CREATE TABLE IF NOT EXISTS workflow_defs (id TEXT PRIMARY KEY, name TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS workflow_runs (id TEXT PRIMARY KEY, def_id TEXT NOT NULL REFERENCES workflow_defs(id), status TEXT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS local_scratch (k TEXT PRIMARY KEY, v TEXT NOT NULL)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("init business schema: %v\nSQL: %s", err, s)
		}
	}
}

func testPolicies() []TableSyncPolicy {
	return []TableSyncPolicy{
		{
			Table:         "users",
			Plane:         PlaneGlobal,
			Mode:          SyncLWW,
			IgnoreColumns: []string{"last_seen_at"},
		},
		{
			Table:        "system_settings",
			Plane:        PlaneGlobal,
			Mode:         SyncLWW,
			RowFilterSQL: `NEW.key NOT IN ('server_public_base_url', 'local_only_key')`,
		},
		{
			Table:        "user_usage_daily",
			Plane:        PlaneShard,
			Mode:         SyncDelta,
			DeltaColumns: []string{"input_tokens", "output_tokens"},
		},
		{
			Table:       "card_store_orders",
			Plane:       PlaneShard,
			Mode:        SyncLWW,
			Durability:  DurabilityQuorumSync,
			SyncKeyCols: []string{"tenant_id", "order_no"},
			SkipColumns: []string{"seq"},
		},
		{
			Table: "workflow_defs",
			Plane: PlaneShard,
			Mode:  SyncLWW,
		},
		{
			Table: "workflow_runs",
			Plane: PlaneShard,
			Mode:  SyncLWW,
		},
		{
			Table: "local_scratch",
			Plane: PlaneShard,
			Mode:  SyncLocalOnly,
		},
	}
}

func TestStrictCoverageGateRejectsUnclassifiedTable(t *testing.T) {
	ctx := context.Background()
	p := openTestProvider(t, filepath.Join(t.TempDir(), "cov.db"))
	initTestBusinessSchema(t, p.Write, false)
	if _, err := p.Write.Exec(`CREATE TABLE forgot_to_classify (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	_, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID:           "main",
		NodeID:         "n1",
		Policies:       testPolicies(),
		StrictCoverage: true,
	})
	if err == nil || !strings.Contains(err.Error(), "forgot_to_classify") {
		t.Fatalf("expected coverage gate to flag forgot_to_classify, got: %v", err)
	}
}

func TestCDCFullEndToEndInvariants(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)

	sharedBlobRoot := t.TempDir()
	bDrv, err := blob.NewLocalFSDriver(sharedBlobRoot)
	if err != nil {
		t.Fatal(err)
	}
	off := &testOffloader{drv: bDrv}

	// Node 1 runs v2 schema (has preferred_lang), Node 2 runs v1 schema (no preferred_lang) -> tests rolling upgrade!
	p1 := openTestProvider(t, filepath.Join(t.TempDir(), "n1.db"))
	p2 := openTestProvider(t, filepath.Join(t.TempDir(), "n2.db"))
	initTestBusinessSchema(t, p1.Write, true)
	initTestBusinessSchema(t, p2.Write, false)

	d1, err := NewDomain(ctx, p1.Write, p1.Read, DomainConfig{
		DBID:             "main",
		NodeID:           "n1",
		ShardID:          "shard-0",
		Policies:         testPolicies(),
		Clock:            clk,
		Offloader:        off,
		OffloadThreshold: 128, // low threshold to exercise >threshold BlobRef offloading
		StrictCoverage:   true,
	})
	if err != nil {
		t.Fatalf("d1: %v", err)
	}
	d2, err := NewDomain(ctx, p2.Write, p2.Read, DomainConfig{
		DBID:             "main",
		NodeID:           "n2",
		ShardID:          "shard-0",
		Policies:         testPolicies(),
		Clock:            clk,
		Offloader:        off,
		OffloadThreshold: 128,
		StrictCoverage:   true,
	})
	if err != nil {
		t.Fatalf("d2: %v", err)
	}

	// 1. Test LWW + Rolling-Upgrade extra column + IgnoreColumns + RowFilterSQL + Large-Column Offloading!
	largeSetting := strings.Repeat("X", 512) // > 128B offload threshold
	if _, err := p1.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name, last_seen_at, preferred_lang) VALUES ('u1', 't1', 'alice@x.com', 'Alice', 100, 'en')`); err != nil {
		t.Fatal(err)
	}
	if _, err := p1.Write.Exec(`INSERT INTO system_settings (key, value_text) VALUES ('feishu_config', ?), ('server_public_base_url', 'https://hub1.x.com')`, largeSetting); err != nil {
		t.Fatal(err)
	}

	nPromoted, err := d1.PromoteDirty(ctx)
	if err != nil {
		t.Fatalf("d1 promote: %v", err)
	}
	if nPromoted != 2 { // users(u1) + system_settings(feishu_config); server_public_base_url MUST be filtered out!
		t.Fatalf("expected 2 promoted ops (RowFilterSQL excludes server_public_base_url), got %d", nPromoted)
	}

	// Updating ignored column last_seen_at must produce ZERO dirty log entries!
	if _, err := p1.Write.Exec(`UPDATE users SET last_seen_at = 999 WHERE id = 'u1'`); err != nil {
		t.Fatal(err)
	}
	if nNoise, err := d1.PromoteDirty(ctx); err != nil || nNoise != 0 {
		t.Fatalf("expected 0 ops for IgnoreColumns update, got %d (err=%v)", nNoise, err)
	}

	// Pull from d1 (v2) and apply to d2 (v1).
	batch1, err := d1.ReadPullBatch(ctx, PlaneGlobal, "shard-0", 0, 100)
	if err != nil {
		t.Fatalf("d1 pull global: %v", err)
	}
	// Verify large column was encoded as TagBlobRef on the wire!
	foundBlobRef := false
	for _, fr := range batch1.Frames {
		for _, c := range fr.Columns {
			if c.Name == "value_text" && c.Tag == wire.TagBlobRef {
				foundBlobRef = true
			}
		}
	}
	if !foundBlobRef {
		t.Fatalf("expected large system_settings.value_text to be offloaded as TagBlobRef")
	}

	// Wire encode/decode round-trip before apply.
	rawWire, err := wire.EncodeBatch(batch1, true)
	if err != nil {
		t.Fatal(err)
	}
	decBatch, err := wire.DecodeBatch(rawWire)
	if err != nil {
		t.Fatal(err)
	}

	applyRes, err := d2.ApplyBatch(ctx, decBatch, P2IncrementalApply)
	if err != nil {
		t.Fatalf("d2 apply v2->v1: %v", err)
	}
	if applyRes.Applied != 2 {
		t.Fatalf("expected 2 applied on d2, got %+v", applyRes)
	}

	// Verify d2 received Alice and hydrated largeSetting, and did NOT receive server_public_base_url!
	var d2Name, d2Large string
	if err := p2.Read.QueryRow(`SELECT display_name FROM users WHERE id = 'u1'`).Scan(&d2Name); err != nil || d2Name != "Alice" {
		t.Fatalf("d2 user mismatch: %q err=%v", d2Name, err)
	}
	if err := p2.Read.QueryRow(`SELECT value_text FROM system_settings WHERE key = 'feishu_config'`).Scan(&d2Large); err != nil || d2Large != largeSetting {
		t.Fatalf("d2 hydrated large setting mismatch: len=%d err=%v", len(d2Large), err)
	}
	var filteredCount int
	_ = p2.Read.QueryRow(`SELECT COUNT(*) FROM system_settings WHERE key = 'server_public_base_url'`).Scan(&filteredCount)
	if filteredCount != 0 {
		t.Fatalf("local-only RowFilterSQL key leaked to peer")
	}

	// Verify backward compatibility: d2 (v1, no preferred_lang) updates Alice's display_name -> d1 (v2) MUST preserve preferred_lang='en'!
	clk.Advance(time.Second)
	if _, err := p2.Write.Exec(`UPDATE users SET display_name = 'Alice-V1' WHERE id = 'u1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}
	b2, err := d2.ReadPullBatch(ctx, PlaneGlobal, "shard-0", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d1.ApplyBatch(ctx, b2, P2IncrementalApply); err != nil {
		t.Fatal(err)
	}
	var d1Name, d1Lang string
	if err := p1.Read.QueryRow(`SELECT display_name, preferred_lang FROM users WHERE id = 'u1'`).Scan(&d1Name, &d1Lang); err != nil {
		t.Fatal(err)
	}
	if d1Name != "Alice-V1" || d1Lang != "en" {
		t.Fatalf("rolling upgrade backward compat failed: name=%q lang=%q", d1Name, d1Lang)
	}

	// 2. Test SyncModeDelta: concurrent increments on BOTH nodes converge to EXACT sum + idempotent replay!
	if _, err := p1.Write.Exec(`INSERT INTO user_usage_daily (tenant_id, user_email, day, input_tokens, output_tokens) VALUES ('t1', 'alice@x.com', '2026-12-28', 100, 50)`); err != nil {
		t.Fatal(err)
	}
	if _, err := p1.Write.Exec(`UPDATE user_usage_daily SET input_tokens = input_tokens + 25, output_tokens = output_tokens + 10 WHERE tenant_id='t1' AND user_email='alice@x.com' AND day='2026-12-28'`); err != nil {
		t.Fatal(err)
	}
	if _, err := p2.Write.Exec(`INSERT INTO user_usage_daily (tenant_id, user_email, day, input_tokens, output_tokens) VALUES ('t1', 'alice@x.com', '2026-12-28', 40, 20)`); err != nil {
		t.Fatal(err)
	}

	// 3. Test AUTOINCREMENT table (card_store_orders): both nodes insert seq=1 with different order_no!
	if _, err := p1.Write.Exec(`INSERT INTO card_store_orders (tenant_id, order_no, amount_cents) VALUES ('t1', 'ORD-N1', 500)`); err != nil {
		t.Fatal(err)
	}
	if _, err := p2.Write.Exec(`INSERT INTO card_store_orders (tenant_id, order_no, amount_cents) VALUES ('t1', 'ORD-N2', 800)`); err != nil {
		t.Fatal(err)
	}

	if _, err := d1.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d2.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}

	s1, err := d1.ReadPullBatch(ctx, PlaneShard, "shard-0", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := d2.ReadPullBatch(ctx, PlaneShard, "shard-0", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d2.ApplyBatch(ctx, s1, P2IncrementalApply); err != nil {
		t.Fatal(err)
	}
	// Replay s1 a second time on d2 -> MUST be 100% idempotent (no double-counting Delta!).
	if _, err := d2.ApplyBatch(ctx, s1, P2IncrementalApply); err != nil {
		t.Fatal(err)
	}
	if _, err := d1.ApplyBatch(ctx, s2, P2IncrementalApply); err != nil {
		t.Fatal(err)
	}

	for name, db := range map[string]*sql.DB{"n1": p1.Read, "n2": p2.Read} {
		var inTok, outTok int64
		if err := db.QueryRow(`SELECT input_tokens, output_tokens FROM user_usage_daily WHERE tenant_id='t1' AND user_email='alice@x.com' AND day='2026-12-28'`).Scan(&inTok, &outTok); err != nil {
			t.Fatalf("%s usage scan: %v", name, err)
		}
		if inTok != 165 || outTok != 80 { // 100+25+40=165, 50+10+20=80
			t.Fatalf("%s delta sum mismatch: got (%d,%d), want (165,80)", name, inTok, outTok)
		}
		var orderCount int
		if err := db.QueryRow(`SELECT COUNT(*) FROM card_store_orders`).Scan(&orderCount); err != nil || orderCount != 2 {
			t.Fatalf("%s card_store_orders count=%d err=%v (want 2 without AUTOINCREMENT collision)", name, orderCount, err)
		}
	}

	// Verify Merkle Checksum equality across nodes on converged tables!
	c1, n1Rows, err := d1.TableMerkleChecksum(ctx, "card_store_orders")
	if err != nil {
		t.Fatal(err)
	}
	c2, n2Rows, err := d2.TableMerkleChecksum(ctx, "card_store_orders")
	if err != nil {
		t.Fatal(err)
	}
	if c1 != c2 || n1Rows != 2 || n2Rows != 2 {
		t.Fatalf("Merkle checksum mismatch: n1=(%x,%d) n2=(%x,%d)", c1, n1Rows, c2, n2Rows)
	}
}

func TestCrossBatchForeignKeyDeferAndReplay(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "fk.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Child workflow_runs arrives BEFORE parent workflow_defs!
	childFrame := wire.RowFrame{
		DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "workflow_runs",
		SyncKey: "'run-1'", Op: wire.OpUpsert,
		HLC: wire.HLC{WallMs: clk.NowMilli(), Logical: 1, NodeID: "n2"},
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "run-1"},
			{Name: "def_id", Tag: wire.TagText, Text: "def-1"},
			{Name: "status", Tag: wire.TagText, Text: "running"},
		},
	}
	res, err := d.ApplyBatch(ctx, &wire.BatchWireFrame{Frames: []wire.RowFrame{childFrame}}, P2IncrementalApply)
	if err != nil {
		t.Fatalf("apply orphan child should defer, not fail batch: %v", err)
	}
	if res.DeferredFK != 1 || res.Applied != 0 {
		t.Fatalf("expected DeferredFK=1 Applied=0, got %+v", res)
	}

	// Replaying 3 times while parent is still absent must NOT duplicate cluster_pending_fk_queue rows!
	for attempt := 1; attempt <= 3; attempt++ {
		rep, rem, err := d.ReplayPendingFK(ctx)
		if err != nil || rep != 0 || rem != 1 {
			t.Fatalf("attempt %d: expected (0,1), got (%d,%d) err=%v", attempt, rep, rem, err)
		}
		var qCount, retries int
		if err := p.Read.QueryRow(`SELECT COUNT(*), COALESCE(MAX(retry_count), 0) FROM cluster_pending_fk_queue`).Scan(&qCount, &retries); err != nil {
			t.Fatal(err)
		}
		if qCount != 1 || retries != attempt {
			t.Fatalf("attempt %d: expected 1 deduplicated queue row with retry_count=%d, got count=%d retries=%d", attempt, attempt, qCount, retries)
		}
	}

	// Now parent arrives.
	parentFrame := wire.RowFrame{
		DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "workflow_defs",
		SyncKey: "'def-1'", Op: wire.OpUpsert,
		HLC: wire.HLC{WallMs: clk.NowMilli(), Logical: 2, NodeID: "n2"},
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "def-1"},
			{Name: "name", Tag: wire.TagText, Text: "Deploy Pipeline"},
		},
	}
	if _, err := d.ApplyBatch(ctx, &wire.BatchWireFrame{Frames: []wire.RowFrame{parentFrame}}, P2IncrementalApply); err != nil {
		t.Fatal(err)
	}
	replayed, rem, err := d.ReplayPendingFK(ctx)
	if err != nil || replayed != 1 || rem != 0 {
		t.Fatalf("expected ReplayPendingFK (1,0), got (%d,%d) err=%v", replayed, rem, err)
	}
	var status string
	if err := p.Read.QueryRow(`SELECT status FROM workflow_runs WHERE id = 'run-1'`).Scan(&status); err != nil || status != "running" {
		t.Fatalf("replayed child row missing: %q err=%v", status, err)
	}
}

func TestPreCommitQuorumSyncZeroGhostCommit(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "quorum.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	orderFrame := wire.RowFrame{
		Table:   "card_store_orders",
		SyncKey: "'t1','ORD-Q1'",
		Op:      wire.OpUpsert,
		Columns: []wire.ColumnValue{
			{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
			{Name: "order_no", Tag: wire.TagText, Text: "ORD-Q1"},
			{Name: "amount_cents", Tag: wire.TagInt64, Int64: 9900},
		},
	}

	// Simulate Quorum network failure -> MUST return error and leave ZERO ghost row locally!
	err = d.PrepareAndCommitQuorumSync(ctx, orderFrame, func(ctx context.Context, batch *wire.BatchWireFrame) error {
		return errors.New("quorum timeout")
	})
	if err == nil {
		t.Fatalf("expected error on quorum failure")
	}
	var cnt int
	_ = p.Read.QueryRow(`SELECT COUNT(*) FROM card_store_orders WHERE order_no = 'ORD-Q1'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("GHOST COMMIT DETECTED! expected 0 local rows after failed quorum sync, got %d", cnt)
	}

	// Now Quorum succeeds -> local commit succeeds atomically.
	err = d.PrepareAndCommitQuorumSync(ctx, orderFrame, func(ctx context.Context, batch *wire.BatchWireFrame) error {
		return nil
	})
	if err != nil {
		t.Fatalf("expected success when quorum succeeds: %v", err)
	}
	_ = p.Read.QueryRow(`SELECT COUNT(*) FROM card_store_orders WHERE order_no = 'ORD-Q1'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("expected 1 committed row after quorum success, got %d", cnt)
	}
}

func TestOnlineSnapshotBootstrapAndIncarnationReset(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p1 := openTestProvider(t, filepath.Join(t.TempDir(), "live.db"))
	initTestBusinessSchema(t, p1.Write, false)
	d1, err := NewDomain(ctx, p1.Write, p1.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p1.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES ('u1', 't1', 'a@x.com', 'LiveUser')`); err != nil {
		t.Fatal(err)
	}

	snapPath := filepath.Join(t.TempDir(), "snap.db")
	info, err := d1.ExportOnlineSnapshot(ctx, snapPath)
	if err != nil {
		t.Fatalf("export online snapshot: %v", err)
	}
	if info.CutSeq < 1 || info.SizeBytes <= 0 {
		t.Fatalf("unexpected snapshot info: %+v", info)
	}

	// Open exported snapshot on a brand-new joining node and reset its incarnation ID.
	p2 := openTestProvider(t, snapPath)
	newInc, err := ResetIncarnationID(ctx, p2.Write)
	if err != nil {
		t.Fatal(err)
	}
	if newInc == d1.IncarnationID() {
		t.Fatalf("expected distinct incarnation ID after snapshot load")
	}
	var name string
	if err := p2.Read.QueryRow(`SELECT display_name FROM users WHERE id = 'u1'`).Scan(&name); err != nil || name != "LiveUser" {
		t.Fatalf("snapshot data missing: %q err=%v", name, err)
	}
}

func TestSyncDeltaCausalDeleteVsNewerDeltaAndFallbackHLCGuard(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "delta_hlc.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Same micro-batch carries an OLDER delete (HLC=100) and a NEWER delta (HLC=200) for the same SyncDelta row.
	// Regardless of batch sorting (upserts/deltas before deletes), the older delete must NOT wipe the newer delta!
	olderDel := wire.RowFrame{
		DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "user_usage_daily",
		SyncKey: "'t1','u@x.com','2026-12-28'", Op: wire.OpDelete,
		HLC: wire.HLC{WallMs: clk.NowMilli() + 100, Logical: 0, NodeID: "n2"},
	}
	newerDelta := wire.RowFrame{
		DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "user_usage_daily",
		SyncKey: "'t1','u@x.com','2026-12-28'", Op: wire.OpDelta,
		OpUID: [16]byte{9, 8, 7, 6},
		HLC:   wire.HLC{WallMs: clk.NowMilli() + 200, Logical: 0, NodeID: "n2"},
		Columns: []wire.ColumnValue{
			{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
			{Name: "user_email", Tag: wire.TagText, Text: "u@x.com"},
			{Name: "day", Tag: wire.TagText, Text: "2026-12-28"},
			{Name: "input_tokens", Tag: wire.TagInt64, Int64: 75},
			{Name: "output_tokens", Tag: wire.TagInt64, Int64: 30},
		},
	}
	if _, err := d.ApplyBatch(ctx, &wire.BatchWireFrame{Frames: []wire.RowFrame{olderDel, newerDelta}}, P2IncrementalApply); err != nil {
		t.Fatalf("apply delta+older delete batch: %v", err)
	}
	var inTok int64
	if err := p.Read.QueryRow(`SELECT input_tokens FROM user_usage_daily WHERE tenant_id='t1' AND user_email='u@x.com' AND day='2026-12-28'`).Scan(&inTok); err != nil || inTok != 75 {
		t.Fatalf("expected newer delta (75) preserved against older delete, got %d err=%v", inTok, err)
	}

	// Trigger applyRowByRowFallback (via an orphan FK child in the same batch as a runaway-clock frame)
	// and verify the runaway-clock frame STILL lands in cluster_apply_dlq instead of bypassing HLC guard!
	orphanChild := wire.RowFrame{
		DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "workflow_runs",
		SyncKey: "'run-orphan'", Op: wire.OpUpsert,
		HLC: wire.HLC{WallMs: clk.NowMilli() + 210, Logical: 0, NodeID: "n2"},
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "run-orphan"},
			{Name: "def_id", Tag: wire.TagText, Text: "missing-def"},
			{Name: "status", Tag: wire.TagText, Text: "queued"},
		},
	}
	runawayFrame := wire.RowFrame{
		DBID: "main", Plane: "global", ShardID: "shard-0", Table: "users",
		SyncKey: "'u-runaway'", Op: wire.OpUpsert,
		HLC: wire.HLC{WallMs: clk.NowMilli() + wire.DefaultMaxHLCDriftMs + 60_000, Logical: 0, NodeID: "n2"},
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "u-runaway"},
			{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
			{Name: "email", Tag: wire.TagText, Text: "bad@x.com"},
			{Name: "display_name", Tag: wire.TagText, Text: "BadClock"},
		},
	}
	res, err := d.ApplyBatch(ctx, &wire.BatchWireFrame{Frames: []wire.RowFrame{orphanChild, runawayFrame}}, P2IncrementalApply)
	if err != nil {
		t.Fatalf("fallback batch should not error: %v", err)
	}
	if res.DeferredFK != 1 || res.DLQ != 1 {
		t.Fatalf("expected DeferredFK=1 DLQ=1 after row-by-row fallback, got %+v", res)
	}
	var badUsers int
	_ = p.Read.QueryRow(`SELECT COUNT(*) FROM users WHERE id = 'u-runaway'`).Scan(&badUsers)
	if badUsers != 0 {
		t.Fatalf("runaway-clock user must not be applied in fallback path, found %d", badUsers)
	}
}

func TestPromoteDirtyLosslessDeltaBurstBeyondLimit(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p1 := openTestProvider(t, filepath.Join(t.TempDir(), "burst1.db"))
	p2 := openTestProvider(t, filepath.Join(t.TempDir(), "burst2.db"))
	initTestBusinessSchema(t, p1.Write, false)
	initTestBusinessSchema(t, p2.Write, false)

	d1, err := NewDomain(ctx, p1.Write, p1.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := NewDomain(ctx, p2.Write, p2.Read, DomainConfig{
		DBID: "main", NodeID: "n2", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Insert 1020 LWW users FIRST, followed by 25 SyncDelta usage rows in one transaction.
	// The 25 usage dirty-log rows sit BEYOND PromoteDirty's LIMIT 1000, while their
	// cluster_dirty_deltas sit inside LIMIT 4000!
	tx, err := p1.Write.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1020; i++ {
		if _, err := tx.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES (?, 't1', ?, 'U')`,
			fmt.Sprintf("u-%04d", i), fmt.Sprintf("u%04d@x.com", i)); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	for i := 0; i < 25; i++ {
		if _, err := tx.Exec(`INSERT INTO user_usage_daily (tenant_id, user_email, day, input_tokens, output_tokens) VALUES ('t1', ?, '2026-12-28', ?, ?)`,
			fmt.Sprintf("delta%02d@x.com", i), 100+i, 50+i); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Promote until dirty queues are completely drained.
	for i := 0; i < 5; i++ {
		n, err := d1.PromoteDirty(ctx)
		if err != nil {
			t.Fatalf("PromoteDirty pass %d: %v", i, err)
		}
		if n == 0 {
			break
		}
	}

	// Pull all shard-plane delta batches from d1 and apply to d2.
	var afterSeq int64
	for page := 0; page < 10; page++ {
		batch, err := d1.ReadPullBatch(ctx, PlaneShard, "shard-0", afterSeq, 500)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch.Frames) == 0 {
			break
		}
		if _, err := d2.ApplyBatch(ctx, batch, P2IncrementalApply); err != nil {
			t.Fatal(err)
		}
		afterSeq = batch.Frames[len(batch.Frames)-1].LocalSeq
		if !batch.HasMore {
			break
		}
	}

	for i := 0; i < 25; i++ {
		var inTok, outTok int
		email := fmt.Sprintf("delta%02d@x.com", i)
		if err := p2.Read.QueryRow(`SELECT input_tokens, output_tokens FROM user_usage_daily WHERE tenant_id='t1' AND user_email=? AND day='2026-12-28'`, email).Scan(&inTok, &outTok); err != nil {
			t.Fatalf("row %s missing on n2: %v", email, err)
		}
		if inTok != 100+i || outTok != 50+i {
			t.Fatalf("row %s delta lost! got (%d,%d), want (%d,%d)", email, inTok, outTok, 100+i, 50+i)
		}
	}
}

func TestRowFilterOutTombstoneAndEmptyPageSkip(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p1 := openTestProvider(t, filepath.Join(t.TempDir(), "rf1.db"))
	p2 := openTestProvider(t, filepath.Join(t.TempDir(), "rf2.db"))
	initTestBusinessSchema(t, p1.Write, false)
	initTestBusinessSchema(t, p2.Write, false)

	// Use a value-based RowFilterSQL so an UPDATE can transition a row from replicated -> filtered out.
	policies := testPolicies()
	for i := range policies {
		if policies[i].Table == "system_settings" {
			policies[i].RowFilterSQL = `NEW.value_text <> 'PRIVATE_SECRET'`
		}
	}

	d1, err := NewDomain(ctx, p1.Write, p1.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: policies, Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	d2, err := NewDomain(ctx, p2.Write, p2.Read, DomainConfig{
		DBID: "main", NodeID: "n2", ShardID: "shard-0", Policies: policies, Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Insert replicated setting -> sync to n2 -> verify present on n2.
	if _, err := p1.Write.Exec(`INSERT INTO system_settings (key, value_text) VALUES ('k_toggle', 'PUBLIC')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d1.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}
	b1, err := d1.ReadPullBatch(ctx, PlaneGlobal, "shard-0", 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d2.ApplyBatch(ctx, b1, P2IncrementalApply); err != nil {
		t.Fatal(err)
	}
	var val string
	if err := p2.Read.QueryRow(`SELECT value_text FROM system_settings WHERE key = 'k_toggle'`).Scan(&val); err != nil || val != "PUBLIC" {
		t.Fatalf("expected PUBLIC on n2, got %q err=%v", val, err)
	}
	afterSeq := b1.Frames[len(b1.Frames)-1].LocalSeq

	// 2. UPDATE value_text to 'PRIVATE_SECRET' (leaves RowFilterSQL) -> upd_filterout MUST emit OpDelete!
	clk.Advance(1000)
	if _, err := p1.Write.Exec(`UPDATE system_settings SET value_text = 'PRIVATE_SECRET' WHERE key = 'k_toggle'`); err != nil {
		t.Fatal(err)
	}
	if n, err := d1.PromoteDirty(ctx); err != nil || n == 0 {
		t.Fatalf("expected filter-out tombstone promoted, n=%d err=%v", n, err)
	}
	b2, err := d1.ReadPullBatch(ctx, PlaneGlobal, "shard-0", afterSeq, 100)
	if err != nil || len(b2.Frames) != 1 || b2.Frames[0].Op != wire.OpDelete {
		t.Fatalf("expected 1 OpDelete frame for filtered-out row, got %+v err=%v", b2, err)
	}
	if _, err := d2.ApplyBatch(ctx, b2, P2IncrementalApply); err != nil {
		t.Fatal(err)
	}
	var cnt int
	_ = p2.Read.QueryRow(`SELECT COUNT(*) FROM system_settings WHERE key = 'k_toggle'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("filtered-out row must be deleted on peer n2, found %d", cnt)
	}
	afterSeq = b2.Frames[0].LocalSeq

	// 3. Inject an entire page of retired/unknown-table rows followed by a live row in cluster_change_log.
	// ReadPullBatch with limit=2 MUST skip the retired page and return the live row instead of wedging!
	for i := 0; i < 4; i++ {
		if _, err := p1.Write.Exec(`
			INSERT INTO cluster_change_log (plane, shard_id, table_name, sync_key_text, op_kind, op_uid, tx_group_id, hlc_wall_ms, hlc_logical, source_node_id, created_at_ms)
			VALUES ('global', 'shard-0', 'retired_old_table', ?, 1, X'0102030405060708090a0b0c0d0e0f10', 0, ?, 0, 'n1', ?)
		`, fmt.Sprintf("'old-%d'", i), clk.NowMilli(), clk.NowMilli()); err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(1000)
	if _, err := p1.Write.Exec(`INSERT INTO system_settings (key, value_text) VALUES ('k_after_retired', 'ALIVE')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d1.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}
	b3, err := d1.ReadPullBatch(ctx, PlaneGlobal, "shard-0", afterSeq, 2)
	if err != nil {
		t.Fatalf("ReadPullBatch past retired page failed: %v", err)
	}
	if len(b3.Frames) != 1 || b3.Frames[0].Table != "system_settings" || b3.Frames[0].SyncKey != "'k_after_retired'" {
		t.Fatalf("expected ReadPullBatch to advance past retired page to live row, got %+v", b3.Frames)
	}
}

func TestInstallTriggersReEnablesAfterSyncLocalOnlyToggle(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "toggle_trg.db"))
	initTestBusinessSchema(t, p.Write, false)

	// 1. Start with users as SyncLWW.
	if _, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Switch users to SyncLocalOnly -> triggers dropped AND registry entry cleared.
	localPolicies := testPolicies()
	for i := range localPolicies {
		if localPolicies[i].Table == "users" {
			localPolicies[i].Mode = SyncLocalOnly
		}
	}
	if _, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: localPolicies, Clock: clk, StrictCoverage: true,
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Switch users BACK to SyncLWW -> triggers MUST be reinstalled and capture new writes!
	d3, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES ('u-reenabled', 't1', 're@x.com', 'Re')`); err != nil {
		t.Fatal(err)
	}
	n, err := d3.PromoteDirty(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expected reinstalled trigger to capture insert after SyncLocalOnly toggle, got n=%d err=%v", n, err)
	}
}

func TestReadPullBatchLargeTxGroupNotSplitAndLiveLWWHLC(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "txgrp.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Insert 12 users and promote them in ONE PromoteDirty call -> all 12 share one tx_group_id.
	for i := 0; i < 12; i++ {
		if _, err := p.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES (?, 't1', ?, ?)`,
			fmt.Sprintf("txu-%02d", i), fmt.Sprintf("txu%02d@x.com", i), "V1"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := d.PromoteDirty(ctx); err != nil || n != 12 {
		t.Fatalf("expected 12 promoted, got %d err=%v", n, err)
	}

	// 2. Apply a remote update from n3 to txu-00 at T+500ms (updates live row + cluster_row_clocks
	// WITHOUT adding a new cluster_change_log entry on n1).
	clk.Advance(500 * time.Millisecond)
	n3HLC := wire.HLC{WallMs: clk.NowMilli(), Logical: 3, NodeID: "n3"}
	remoteBatch := &wire.BatchWireFrame{
		SourceNodeID: "n3",
		Frames: []wire.RowFrame{{
			DBID: "main", Plane: "global", ShardID: "shard-0", Table: "users",
			SyncKey: "'txu-00'", Op: wire.OpUpsert, HLC: n3HLC,
			Columns: []wire.ColumnValue{
				{Name: "id", Tag: wire.TagText, Text: "txu-00"},
				{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
				{Name: "email", Tag: wire.TagText, Text: "txu00@x.com"},
				{Name: "display_name", Tag: wire.TagText, Text: "FromN3"},
			},
		}},
	}
	if res, err := d.ApplyBatch(ctx, remoteBatch, P2IncrementalApply); err != nil || res.Applied != 1 {
		t.Fatalf("apply n3 update: res=%+v err=%v", res, err)
	}

	// 3. Pull with limit=5 (< 12): ReadPullBatch MUST extend to include all 12 rows of the single
	// tx_group_id (never splitting mid-tx) and HasMore must be false.
	batch, err := d.ReadPullBatch(ctx, PlaneGlobal, "shard-0", 0, 5)
	if err != nil {
		t.Fatalf("ReadPullBatch: %v", err)
	}
	if len(batch.Frames) != 12 || batch.HasMore {
		t.Fatalf("expected full atomic tx_group_id (12 frames, HasMore=false), got len=%d HasMore=%v", len(batch.Frames), batch.HasMore)
	}
	// Verify hydrated txu-00 carries live content 'FromN3' AND live clock n3HLC (not stale seq=1 HLC)!
	found := false
	for _, fr := range batch.Frames {
		if fr.SyncKey == "'txu-00'" {
			found = true
			if fr.HLC != n3HLC {
				t.Fatalf("expected hydrated txu-00 HLC=%s to match live cluster_row_clocks, got %s", n3HLC, fr.HLC)
			}
			for _, c := range fr.Columns {
				if c.Name == "display_name" && c.Text != "FromN3" {
					t.Fatalf("expected hydrated display_name=FromN3, got %q", c.Text)
				}
			}
		}
	}
	if !found {
		t.Fatalf("txu-00 not found in pulled batch")
	}
}

func TestCausalDirtyVsApplyPreservesNewerLocalWrite(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "dirtyguard.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// T=0: initial insert and promotion.
	if _, err := p.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES ('u-guard', 't1', 'g@x.com', 'Init')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}

	// T=200ms: local write updates u-guard to 'LocalNew' (unpromoted, sitting in cluster_dirty_log).
	clk.Advance(200 * time.Millisecond)
	if _, err := p.Write.Exec(`UPDATE users SET display_name = 'LocalNew' WHERE id = 'u-guard'`); err != nil {
		t.Fatal(err)
	}

	// Delayed remote frame from n2 with OLDER timestamp T=150ms arrives via ApplyBatch BEFORE PromoteDirty!
	olderRemote := &wire.BatchWireFrame{
		SourceNodeID: "n2",
		Frames: []wire.RowFrame{{
			DBID: "main", Plane: "global", ShardID: "shard-0", Table: "users",
			SyncKey: "'u-guard'", Op: wire.OpUpsert,
			HLC: wire.HLC{WallMs: 1_700_000_000_150, Logical: 0, NodeID: "n2"},
			Columns: []wire.ColumnValue{
				{Name: "id", Tag: wire.TagText, Text: "u-guard"},
				{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
				{Name: "email", Tag: wire.TagText, Text: "g@x.com"},
				{Name: "display_name", Tag: wire.TagText, Text: "RemoteOlder"},
			},
		}},
	}
	res, err := d.ApplyBatch(ctx, olderRemote, P2IncrementalApply)
	if err != nil {
		t.Fatalf("ApplyBatch older remote: %v", err)
	}
	if res.Applied != 0 || res.Skipped != 1 {
		t.Fatalf("expected older remote frame skipped to protect unpromoted local write, got %+v", res)
	}
	var name string
	if err := p.Read.QueryRow(`SELECT display_name FROM users WHERE id = 'u-guard'`).Scan(&name); err != nil || name != "LocalNew" {
		t.Fatalf("newer unpromoted local write was clobbered! got %q err=%v", name, err)
	}

	// A genuinely NEWER remote frame at T=300ms still wins cleanly.
	newerRemote := &wire.BatchWireFrame{
		SourceNodeID: "n2",
		Frames: []wire.RowFrame{{
			DBID: "main", Plane: "global", ShardID: "shard-0", Table: "users",
			SyncKey: "'u-guard'", Op: wire.OpUpsert,
			HLC: wire.HLC{WallMs: 1_700_000_000_300, Logical: 0, NodeID: "n2"},
			Columns: []wire.ColumnValue{
				{Name: "id", Tag: wire.TagText, Text: "u-guard"},
				{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
				{Name: "email", Tag: wire.TagText, Text: "g@x.com"},
				{Name: "display_name", Tag: wire.TagText, Text: "RemoteNewer"},
			},
		}},
	}
	res2, err := d.ApplyBatch(ctx, newerRemote, P2IncrementalApply)
	if err != nil || res2.Applied != 1 {
		t.Fatalf("expected newer remote frame applied, got res=%+v err=%v", res2, err)
	}
	if err := p.Read.QueryRow(`SELECT display_name FROM users WHERE id = 'u-guard'`).Scan(&name); err != nil || name != "RemoteNewer" {
		t.Fatalf("expected RemoteNewer, got %q err=%v", name, err)
	}
}

func TestPruneChangeLogReleasesNeverAckedPeerAfterLagGrace(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "prune_grace.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 10; i++ {
		if _, err := p.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES (?, 't1', ?, ?)`,
			fmt.Sprintf("pg-%d", i), fmt.Sprintf("pg%d@x.com", i), "V1"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}

	// Within lagGrace (10m), never-acked peer "n-ghost" conservatively holds retention (deletedOps == 0).
	graceMs := int64((10 * time.Minute) / time.Millisecond)
	del1, _, err := d.PruneChangeLog(ctx, PlaneGlobal, "shard-0", []string{"n-ghost"}, 3, graceMs, DefaultTombstoneRetentionMs)
	if err != nil {
		t.Fatalf("PruneChangeLog within grace: %v", err)
	}
	if del1 != 0 {
		t.Fatalf("expected 0 deleted ops while never-acked peer is within lag grace, got %d", del1)
	}

	// After lagGrace elapses (11m), n-ghost must stop pinning cluster_change_log so tail trims to retainedWindow=3!
	clk.Advance(11 * time.Minute)
	del2, _, err := d.PruneChangeLog(ctx, PlaneGlobal, "shard-0", []string{"n-ghost"}, 3, graceMs, DefaultTombstoneRetentionMs)
	if err != nil {
		t.Fatalf("PruneChangeLog past grace: %v", err)
	}
	if del2 != 7 {
		t.Fatalf("expected 7 deleted ops after lagGrace elapsed for never-acked peer, got %d", del2)
	}
}

func TestReplayPendingFKSortsParentsFirstAndRespectsCancel(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "fk_order.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	childFrame := wire.RowFrame{
		DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "workflow_runs",
		SyncKey: "'run-1'", Op: wire.OpUpsert,
		HLC: wire.HLC{WallMs: clk.NowMilli(), Logical: 1, NodeID: "n2"},
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "run-1"},
			{Name: "def_id", Tag: wire.TagText, Text: "def-1"},
			{Name: "status", Tag: wire.TagText, Text: "running"},
		},
	}
	parentFrame := wire.RowFrame{
		DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "workflow_defs",
		SyncKey: "'def-1'", Op: wire.OpUpsert,
		HLC: wire.HLC{WallMs: clk.NowMilli(), Logical: 2, NodeID: "n2"},
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "def-1"},
			{Name: "name", Tag: wire.TagText, Text: "Deploy"},
		},
	}

	// Enqueue child BEFORE parent (child.id < parent.id).
	if err := d.enqueuePendingFK(ctx, &childFrame, "fk_missing", clk.NowMilli()); err != nil {
		t.Fatal(err)
	}
	if err := d.enqueuePendingFK(ctx, &parentFrame, "fk_missing", clk.NowMilli()); err != nil {
		t.Fatal(err)
	}

	// Canceled ctx must abort without incrementing retry_count on queued items.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := d.ReplayPendingFK(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from ReplayPendingFK, got %v", err)
	}
	var retries int
	if err := p.Read.QueryRow(`SELECT MAX(retry_count) FROM cluster_pending_fk_queue`).Scan(&retries); err != nil || retries != 0 {
		t.Fatalf("canceled ReplayPendingFK must not burn retry_count, got %d err=%v", retries, err)
	}

	// One active ReplayPendingFK pass must sort parent before child and resolve BOTH rows in a single pass!
	replayed, remaining, err := d.ReplayPendingFK(ctx)
	if err != nil || replayed != 2 || remaining != 0 {
		t.Fatalf("expected single-pass FK resolution (replayed=2, remaining=0), got replayed=%d remaining=%d err=%v", replayed, remaining, err)
	}
}

type countingOffloader struct {
	inner    *testOffloader
	putCalls int
	getCalls int
}

func (c *countingOffloader) PutOffload(ns string, data []byte) ([32]byte, error) {
	c.putCalls++
	return c.inner.PutOffload(ns, data)
}

func (c *countingOffloader) GetOffload(ns string, hash [32]byte) ([]byte, error) {
	c.getCalls++
	return c.inner.GetOffload(ns, hash)
}

func TestQuorumSyncAtomicCommitAndRejectsFKAndLocalOnly(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "quorum_atomic.db"))
	initTestBusinessSchema(t, p.Write, false)
	drv, err := blob.NewLocalFSDriver(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		t.Fatal(err)
	}
	off := &countingOffloader{inner: &testOffloader{drv: drv}}
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID:             "main",
		NodeID:           "n1",
		ShardID:          "shard-0",
		Policies:         testPolicies(),
		Clock:            clk,
		Offloader:        off,
		OffloadThreshold: 64,
		StrictCoverage:   true,
	})
	if err != nil {
		t.Fatal(err)
	}

	hookFired := 0
	d.OnTableApplied("users", func(_ AppliedEvent) { hookFired++ })

	// 1. SyncLocalOnly table MUST be rejected before touching replicateQuorumFn.
	quorumCalled := false
	localErr := d.PrepareAndCommitQuorumSync(ctx, wire.RowFrame{
		Table: "local_cache", SyncKey: "'k1'", Op: wire.OpUpsert,
		Columns: []wire.ColumnValue{{Name: "k", Tag: wire.TagText, Text: "k1"}, {Name: "v", Tag: wire.TagText, Text: "v1"}},
	}, func(_ context.Context, _ *wire.BatchWireFrame) error {
		quorumCalled = true
		return nil
	})
	if localErr == nil || quorumCalled {
		t.Fatalf("expected SyncLocalOnly rejection before quorum call, err=%v called=%v", localErr, quorumCalled)
	}

	// 2. Large-column QuorumSync commits row + cluster_change_log atomically, fires hook,
	//    persists HLC watermark, and does NOT redundantly re-read the freshly offloaded blob!
	bigName := strings.Repeat("Q", 128)
	if err := d.PrepareAndCommitQuorumSync(ctx, wire.RowFrame{
		Table: "users", SyncKey: "'u-qbig'", Op: wire.OpUpsert,
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "u-qbig"},
			{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
			{Name: "email", Tag: wire.TagText, Text: "qbig@example.com"},
			{Name: "display_name", Tag: wire.TagText, Text: bigName},
		},
	}, func(_ context.Context, batch *wire.BatchWireFrame) error {
		// Wire batch sent to peers must carry the offloaded TagBlobRef.
		foundRef := false
		for _, c := range batch.Frames[0].Columns {
			if c.Name == "display_name" && c.Tag == wire.TagBlobRef {
				foundRef = true
			}
		}
		if !foundRef {
			t.Errorf("expected offloaded TagBlobRef on wire batch")
		}
		return nil
	}); err != nil {
		t.Fatalf("QuorumSync large column failed: %v", err)
	}
	if off.putCalls != 1 || off.getCalls != 0 {
		t.Fatalf("expected 1 PutOffload and 0 redundant GetOffload on originator, got put=%d get=%d", off.putCalls, off.getCalls)
	}
	if hookFired != 1 {
		t.Fatalf("expected OnTableApplied hook once, got %d", hookFired)
	}
	var gotName string
	if err := p.Read.QueryRow(`SELECT display_name FROM users WHERE id = 'u-qbig'`).Scan(&gotName); err != nil || gotName != bigName {
		t.Fatalf("expected hydrated display_name in local users table, got len=%d err=%v", len(gotName), err)
	}
	var logCnt int
	if err := p.Read.QueryRow(`SELECT COUNT(*) FROM cluster_change_log WHERE table_name = 'users' AND sync_key_text = '''u-qbig'''`).Scan(&logCnt); err != nil || logCnt != 1 {
		t.Fatalf("expected 1 atomic cluster_change_log entry, got %d err=%v", logCnt, err)
	}

	// 3. Local FK violation MUST reject QuorumSync cleanly with ZERO change_log & ZERO pending_fk rows.
	fkErr := d.PrepareAndCommitQuorumSync(ctx, wire.RowFrame{
		Table: "workflow_runs", SyncKey: "'run-orphan'", Op: wire.OpUpsert,
		Columns: []wire.ColumnValue{
			{Name: "id", Tag: wire.TagText, Text: "run-orphan"},
			{Name: "def_id", Tag: wire.TagText, Text: "missing-def"},
			{Name: "status", Tag: wire.TagText, Text: "pending"},
		},
	}, func(_ context.Context, _ *wire.BatchWireFrame) error { return nil })
	if fkErr == nil {
		t.Fatalf("expected FK violation error on QuorumSync orphan child")
	}
	var fkLogCnt, fkQueueCnt int
	_ = p.Read.QueryRow(`SELECT COUNT(*) FROM cluster_change_log WHERE table_name = 'workflow_runs'`).Scan(&fkLogCnt)
	_ = p.Read.QueryRow(`SELECT COUNT(*) FROM cluster_pending_fk_queue WHERE table_name = 'workflow_runs'`).Scan(&fkQueueCnt)
	if fkLogCnt != 0 || fkQueueCnt != 0 {
		t.Fatalf("rejected QuorumSync FK must write 0 change_log and 0 pending_fk rows, got log=%d queue=%d", fkLogCnt, fkQueueCnt)
	}
}

func TestApplyRowByRowFallbackPersistsHLCAndRestoresApplyGuard(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "fallback_hlc.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	remoteWall := clk.NowMilli() + 5000
	batch := &wire.BatchWireFrame{
		SourceNodeID: "n2",
		Frames: []wire.RowFrame{
			{
				DBID: "main", Plane: "global", ShardID: "shard-0", Table: "users",
				SyncKey: "'u-fb'", Op: wire.OpUpsert,
				HLC: wire.HLC{WallMs: remoteWall, Logical: 3, NodeID: "n2"},
				Columns: []wire.ColumnValue{
					{Name: "id", Tag: wire.TagText, Text: "u-fb"},
					{Name: "tenant_id", Tag: wire.TagText, Text: "t1"},
					{Name: "email", Tag: wire.TagText, Text: "fb@example.com"},
					{Name: "display_name", Tag: wire.TagText, Text: "FallbackOK"},
				},
			},
			{
				DBID: "main", Plane: "shard", ShardID: "shard-0", Table: "workflow_runs",
				SyncKey: "'run-fb-orphan'", Op: wire.OpUpsert,
				HLC: wire.HLC{WallMs: remoteWall, Logical: 4, NodeID: "n2"},
				Columns: []wire.ColumnValue{
					{Name: "id", Tag: wire.TagText, Text: "run-fb-orphan"},
					{Name: "def_id", Tag: wire.TagText, Text: "no-such-def"},
					{Name: "status", Tag: wire.TagText, Text: "running"},
				},
			},
		},
	}

	res, err := d.ApplyBatch(ctx, batch, P2IncrementalApply)
	if err != nil {
		t.Fatalf("ApplyBatch fallback failed: %v", err)
	}
	if res.Applied != 1 || res.DeferredFK != 1 {
		t.Fatalf("expected Applied=1 DeferredFK=1 via row-by-row fallback, got %+v", res)
	}
	var guard int
	if err := p.Read.QueryRow(`SELECT applying FROM cluster_apply_guard WHERE id = 1`).Scan(&guard); err != nil || guard != 0 {
		t.Fatalf("expected cluster_apply_guard=0 after fallback, got %d err=%v", guard, err)
	}
	var persistedWall int64
	if err := p.Read.QueryRow(`SELECT int_val FROM cluster_local_meta WHERE key = ?`, metaKeyLastHLCWall).Scan(&persistedWall); err != nil || persistedWall < remoteWall {
		t.Fatalf("expected persisted HLC wall >= %d after fallback, got %d err=%v", remoteWall, persistedWall, err)
	}
}

func TestPruneAndMinUnackedSeqImmuneToCrossPlaneSeqGaps(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "cross_plane_prune.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Create 3 PlaneGlobal writes (users), then 50 PlaneShard writes (workflow_defs),
	//    then 1 more PlaneGlobal write so PlaneGlobal's maxSeq jumps far beyond its own row count.
	for i := 1; i <= 3; i++ {
		if _, err := p.Write.Exec(fmt.Sprintf(`INSERT INTO users (id, tenant_id, email, display_name) VALUES ('ug-%d', 't1', 'ug%d@x.com', 'U%d')`, i, i, i)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.PromoteDirty(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 50; i++ {
		if _, err := p.Write.Exec(fmt.Sprintf(`INSERT INTO workflow_defs (id, name) VALUES ('wd-%d', 'Def%d')`, i, i)); err != nil {
			t.Fatal(err)
		}
		if _, err := d.PromoteDirty(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES ('ug-4', 't1', 'ug4@x.com', 'U4')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}

	// 2. PlaneGlobal has only 4 rows total -> retainedWindow=5 MUST delete 0 rows!
	del0, _, err := d.PruneChangeLog(ctx, PlaneGlobal, "shard-0", nil, 5, 0, DefaultTombstoneRetentionMs)
	if err != nil {
		t.Fatalf("PruneChangeLog(window=5): %v", err)
	}
	if del0 != 0 {
		t.Fatalf("cross-plane seq gap caused over-pruning: expected 0 deleted global ops, got %d", del0)
	}

	// 3. MinUnackedSeq(PlaneGlobal, fallbackWindow=5) MUST return 0 (retain all 4 global rows for Drain)!
	if floor := d.MinUnackedSeq(ctx, PlaneGlobal, "shard-0", nil, 5); floor != 0 {
		t.Fatalf("expected MinUnackedSeq=0 when global plane has <=5 ops, got %d", floor)
	}

	// 4. With retainedWindow=3, PruneChangeLog MUST delete exactly 1 oldest global op (leaving 3 newest).
	del1, _, err := d.PruneChangeLog(ctx, PlaneGlobal, "shard-0", nil, 3, 0, DefaultTombstoneRetentionMs)
	if err != nil {
		t.Fatalf("PruneChangeLog(window=3): %v", err)
	}
	if del1 != 1 {
		t.Fatalf("expected exactly 1 pruned global op with retainedWindow=3, got %d", del1)
	}
	var remainingGlobal int
	if err := p.Read.QueryRow(`SELECT COUNT(*) FROM cluster_change_log WHERE plane = 'global'`).Scan(&remainingGlobal); err != nil || remainingGlobal != 3 {
		t.Fatalf("expected 3 remaining global ops, got %d err=%v", remainingGlobal, err)
	}
}

func TestRowFilterNullTransitionEmitsTombstoneAndPolicyValidation(t *testing.T) {
	ctx := context.Background()
	clk := wire.NewFakeClock(1_700_000_000_000)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "filter_null.db"))
	if _, err := p.Write.Exec(`CREATE TABLE filtered_items (id TEXT PRIMARY KEY, scope TEXT)`); err != nil {
		t.Fatal(err)
	}

	// 1. Policy validation: SyncKeyCol in SkipColumns and SyncDelta with empty DeltaColumns must fail fast.
	if _, err := InspectTableSchema(ctx, p.Write, TableSyncPolicy{
		Table: "filtered_items", Plane: PlaneGlobal, Mode: SyncLWW,
		SyncKeyCols: []string{"id"}, SkipColumns: []string{"id"},
	}); err == nil {
		t.Fatalf("expected error when SyncKeyCol is also in SkipColumns")
	}
	if _, err := InspectTableSchema(ctx, p.Write, TableSyncPolicy{
		Table: "filtered_items", Plane: PlaneGlobal, Mode: SyncLWW,
		SyncKeyCols: []string{"id"}, IgnoreColumns: []string{"id"},
	}); err == nil {
		t.Fatalf("expected error when SyncKeyCol is also in IgnoreColumns")
	}
	if _, err := InspectTableSchema(ctx, p.Write, TableSyncPolicy{
		Table: "filtered_items", Plane: PlaneShard, Mode: SyncDelta,
	}); err == nil {
		t.Fatalf("expected error when SyncDelta has no DeltaColumns")
	}
	if _, err := InspectTableSchema(ctx, p.Write, TableSyncPolicy{
		Table: "filtered_items", Plane: PlaneShard, Mode: SyncDelta,
		DeltaColumns: []string{"scope"}, SkipColumns: []string{"scope"},
	}); err == nil {
		t.Fatalf("expected error when DeltaColumn is also in SkipColumns")
	}

	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Clock: clk, StrictCoverage: true,
		Policies: []TableSyncPolicy{{
			Table: "filtered_items", Plane: PlaneGlobal, Mode: SyncLWW,
			RowFilterSQL: `new.scope = 'shared'`,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 2. Idle PromoteDirty fast-path returns (0, nil).
	if n, err := d.PromoteDirty(ctx); err != nil || n != 0 {
		t.Fatalf("idle PromoteDirty expected (0, nil), got (%d, %v)", n, err)
	}

	// 3. Insert matching row, promote, verify ReadPullBatch & TableMerkleChecksum handle lowercase new.,
	//    then UPDATE scope -> NULL (SQL 3-valued logic edge case).
	if _, err := p.Write.Exec(`INSERT INTO filtered_items (id, scope) VALUES ('item-1', 'shared')`); err != nil {
		t.Fatal(err)
	}
	if n, err := d.PromoteDirty(ctx); err != nil || n != 1 {
		t.Fatalf("expected 1 promoted upsert, got %d err=%v", n, err)
	}
	upBatch, err := d.ReadPullBatch(ctx, PlaneGlobal, "shard-0", 0, 50)
	if err != nil || len(upBatch.Frames) != 1 || upBatch.Frames[0].Op != wire.OpUpsert {
		t.Fatalf("ReadPullBatch with lowercase new. filter failed: %+v err=%v", upBatch, err)
	}
	if _, cnt, err := d.TableMerkleChecksum(ctx, "filtered_items"); err != nil || cnt != 1 {
		t.Fatalf("TableMerkleChecksum with lowercase new. filter failed: cnt=%d err=%v", cnt, err)
	}
	if _, err := p.Write.Exec(`UPDATE filtered_items SET scope = NULL WHERE id = 'item-1'`); err != nil {
		t.Fatal(err)
	}
	if n, err := d.PromoteDirty(ctx); err != nil || n != 1 {
		t.Fatalf("expected NULL filter transition to emit 1 tombstone, got %d err=%v", n, err)
	}
	batch, err := d.ReadPullBatch(ctx, PlaneGlobal, "shard-0", 0, 50)
	if err != nil || len(batch.Frames) != 1 || batch.Frames[0].Op != wire.OpDelete {
		t.Fatalf("expected coalesced OpDelete tombstone after NULL transition, got %+v err=%v", batch, err)
	}

	// 4. Verify idx_cpfk_table_key exists on cluster_pending_fk_queue.
	var idxName string
	if err := p.Read.QueryRow(`SELECT name FROM sqlite_master WHERE type='index' AND name='idx_cpfk_table_key'`).Scan(&idxName); err != nil || idxName != "idx_cpfk_table_key" {
		t.Fatalf("expected idx_cpfk_table_key index, got %q err=%v", idxName, err)
	}
}

func TestPruneChangeLogHorizonMatchesDeletedBatchMax(t *testing.T) {
	ctx := context.Background()
	baseWall := int64(1_700_000_000_000)
	clk := wire.NewFakeClock(baseWall)
	p := openTestProvider(t, filepath.Join(t.TempDir(), "tomb-horizon.db"))
	initTestBusinessSchema(t, p.Write, false)
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID: "main", NodeID: "n1", ShardID: "shard-0", Policies: testPolicies(), Clock: clk, StrictCoverage: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Insert a tombstone at T=baseWall, then advance clock well past retention (e.g. +10d with 1d retention).
	// The deleted tombstone's deleted_at_ms is baseWall, while tombCutoff is baseWall + 9d.
	// PruneChangeLog must advance tombstone_horizon_ms to baseWall (the actual deleted max), NOT tombCutoff!
	if _, err := p.Write.Exec(`INSERT INTO users (id, tenant_id, email, display_name) VALUES ('u-del', 't1', 'd@x.com', 'D')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Write.Exec(`DELETE FROM users WHERE id = 'u-del'`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}

	retentionMs := int64(24 * time.Hour / time.Millisecond)
	clk.Advance(10 * 24 * time.Hour)
	_, deletedTombs, err := d.PruneChangeLog(ctx, PlaneGlobal, "shard-0", nil, 100, 0, retentionMs)
	if err != nil {
		t.Fatalf("PruneChangeLog: %v", err)
	}
	if deletedTombs != 1 {
		t.Fatalf("expected 1 deleted tombstone, got %d", deletedTombs)
	}
	horizon, err := GetTombstoneHorizonMs(ctx, p.Read)
	if err != nil {
		t.Fatal(err)
	}
	if horizon != baseWall {
		t.Fatalf("expected tombstone_horizon_ms=%d (actual deleted max), got %d", baseWall, horizon)
	}
	// A peer that synced at baseWall+1h (after the deleted tombstone, before tombCutoff) MUST NOT be flagged stale!
	stale, _, err := d.CheckStalePeerBeyondHorizon(ctx, baseWall+int64(time.Hour/time.Millisecond))
	if err != nil || stale {
		t.Fatalf("expected peer synced after deleted tombstone not to be stale, got stale=%v err=%v", stale, err)
	}

	// LoadPersistedHLC must propagate DB/context errors instead of returning (0, 0, nil).
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := LoadPersistedHLC(canceledCtx, p.Read); err == nil {
		t.Fatalf("expected LoadPersistedHLC to propagate canceled context error")
	}
}

func TestPeerCursorAckTrimAndBlankPeerIDGuard(t *testing.T) {
	ctx := context.Background()
	p := openTestProvider(t, filepath.Join(t.TempDir(), "peer_cursor_trim.db"))
	clk := wire.NewFakeClock(1_700_000_000_000)
	if _, err := p.Write.Exec(`CREATE TABLE items (id TEXT PRIMARY KEY, val TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	d, err := NewDomain(ctx, p.Write, p.Read, DomainConfig{
		DBID:    "main",
		NodeID:  "n1",
		ShardID: "shard-0",
		Clock:   clk,
		Policies: []TableSyncPolicy{
			{Table: "items", Plane: PlaneGlobal, Mode: SyncLWW},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := d.RecordPeerAck(ctx, "  ", PlaneGlobal, "shard-0", 1, 1); err == nil {
		t.Fatalf("expected RecordPeerAck to reject blank peerID")
	}
	if _, err := d.UpdatePeerCursor(ctx, "  ", PlaneGlobal, "shard-0", 1, 1, ""); err == nil {
		t.Fatalf("expected UpdatePeerCursor to reject blank peerID")
	}
	if inc, seq, err := d.GetPeerCursor(ctx, "  ", PlaneGlobal, "shard-0"); err != nil || inc != 0 || seq != 0 {
		t.Fatalf("expected blank GetPeerCursor to return 0,0,nil, got %d,%d,%v", inc, seq, err)
	}

	if err := d.RecordPeerAck(ctx, " n2 ", PlaneGlobal, " shard-0 ", 5, 1); err != nil {
		t.Fatalf("RecordPeerAck trimmed: %v", err)
	}
	if _, err := d.UpdatePeerCursor(ctx, " n2 ", PlaneGlobal, " shard-0 ", 42, 7, ""); err != nil {
		t.Fatalf("UpdatePeerCursor trimmed: %v", err)
	}
	inc, seq, err := d.GetPeerCursor(ctx, "n2", PlaneGlobal, "shard-0")
	if err != nil || inc != 42 || seq != 7 {
		t.Fatalf("expected trimmed cursor (42, 7), got (%d, %d) err=%v", inc, seq, err)
	}

	// Ensure blank peer ID in peerIDs does not pin PruneChangeLog.
	for i := 0; i < 3; i++ {
		if _, err := p.Write.Exec(`INSERT INTO items (id, val) VALUES (?, ?)`, fmt.Sprintf("k-%d", i), "v"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.PromoteDirty(ctx); err != nil {
		t.Fatal(err)
	}
	deletedOps, _, err := d.PruneChangeLog(ctx, PlaneGlobal, "shard-0", []string{"", "   ", "n2"}, 1, 0, DefaultTombstoneRetentionMs)
	if err != nil {
		t.Fatalf("PruneChangeLog with blank peerIDs: %v", err)
	}
	if deletedOps == 0 {
		t.Fatalf("expected blank peerIDs not to pin change log")
	}
}
