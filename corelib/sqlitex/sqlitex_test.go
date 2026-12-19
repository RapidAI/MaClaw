package sqlitex

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sqlite "modernc.org/sqlite"
)

func newTestProvider(t *testing.T, cfg Config) *Provider {
	t.Helper()
	if cfg.DSN == "" {
		cfg.DSN = filepath.Join(t.TempDir(), "test.db")
	}
	p, err := NewProvider(cfg)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func TestIsBusyMatchesSQLiteText(t *testing.T) {
	if !IsBusy(errors.New("write monitor lease failed: database is locked (SQLITE_BUSY)")) {
		t.Fatal("expected busy")
	}
	if IsBusy(errors.New("no such table: ha_sync_ops")) {
		t.Fatal("schema error is not busy")
	}
	if IsBusy(context.Canceled) {
		t.Fatal("context cancellation is not busy")
	}
	if IsBusy(nil) {
		t.Fatal("nil is not busy")
	}
}

func TestIsConstraintClassification(t *testing.T) {
	if !IsConstraint(errors.New("constraint failed: UNIQUE constraint failed: t.id (1555)")) {
		t.Fatal("unique violation should be a constraint error")
	}
	if IsConstraint(errors.New("database is locked")) {
		t.Fatal("busy is not a constraint error")
	}
}

func TestConnectionPragmasIgnoreNamesInFilePath(t *testing.T) {
	path := filepath.Join("data", "synchronous", "foreign_keys", "busy_timeout.db")
	existing := connectionPragmaSet(dsnQuery(path))
	if len(existing) != 0 {
		t.Fatalf("file path must not count as DSN pragmas: %#v", existing)
	}
	stmts := strings.Join(connectionPragmas(Config{BusyTimeoutMS: 1000, WAL: true, CacheSizeKB: 256}, existing), "|")
	for _, want := range []string{"foreign_keys", "busy_timeout = 1000", "synchronous = NORMAL", "temp_store = MEMORY", "cache_size = -256", "wal_autocheckpoint = 2000"} {
		if !strings.Contains(stmts, want) {
			t.Fatalf("missing %s in %s", want, stmts)
		}
	}
	// A pragma the DSN already sets wins and must not be duplicated.
	dsn := "file:hub.db?_pragma=foreign_keys(0)"
	stmts2 := strings.Join(connectionPragmas(Config{BusyTimeoutMS: 1000, WAL: true}, connectionPragmaSet(dsnQuery(dsn))), "|")
	if strings.Contains(stmts2, "foreign_keys") {
		t.Fatalf("foreign_keys was duplicated: %s", stmts2)
	}
	if !strings.Contains(stmts2, "busy_timeout = 1000") {
		t.Fatalf("busy_timeout missing: %s", stmts2)
	}
}

func TestWithImmediateTxLockDSN(t *testing.T) {
	if got := withImmediateTxLock("data/hub.db"); got != "data/hub.db?_txlock=immediate" {
		t.Fatalf("plain dsn = %s", got)
	}
	if got := withImmediateTxLock("file:hub.db?mode=rwc"); got != "file:hub.db?mode=rwc&_txlock=immediate" {
		t.Fatalf("file dsn = %s", got)
	}
	if got := withImmediateTxLock("file:hub.db?_txlock=deferred"); got != "file:hub.db?_txlock=deferred" {
		t.Fatalf("existing txlock overwritten: %s", got)
	}
	if got := withImmediateTxLock(":memory:"); got != ":memory:" {
		t.Fatalf("memory dsn changed: %s", got)
	}
}

// cache_size is a connection-scoped pragma and used to be applied by one
// DB.Exec on the writer only. Every pooled connection must see it now.
func TestCacheSizeAppliesToEveryPooledConnection(t *testing.T) {
	p := newTestProvider(t, Config{
		WAL:               true,
		BusyTimeoutMS:     3000,
		CacheSizeKB:       1234,
		MaxWriteOpenConns: 2,
		MaxWriteIdleConns: 2,
		MaxReadOpenConns:  2,
		MaxReadIdleConns:  2,
	})
	ctx := context.Background()
	check := func(db *sql.DB, label string) {
		conns := make([]*sql.Conn, 0, 2)
		for i := 0; i < 2; i++ {
			c, err := db.Conn(ctx)
			if err != nil {
				t.Fatalf("%s conn %d: %v", label, i, err)
			}
			conns = append(conns, c)
		}
		for i, c := range conns {
			var size int
			if err := c.QueryRowContext(ctx, "PRAGMA cache_size").Scan(&size); err != nil {
				t.Fatalf("%s cache_size %d: %v", label, i, err)
			}
			if size != -1234 {
				t.Fatalf("%s conn %d cache_size = %d, want -1234", label, i, size)
			}
			_ = c.Close()
		}
	}
	check(p.Write, "write")
	check(p.Read, "read")
}

func TestAutoVacuumAppliedBeforeWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "autovacuum.db")
	p := newTestProvider(t, Config{DSN: path, WAL: true, AutoVacuum: "incremental"})
	ctx := context.Background()
	var mode int
	if err := p.Read.QueryRowContext(ctx, "PRAGMA auto_vacuum").Scan(&mode); err != nil {
		t.Fatalf("auto_vacuum: %v", err)
	}
	if mode != 2 {
		t.Fatalf("auto_vacuum = %d, want INCREMENTAL (2)", mode)
	}
	var journal string
	if err := p.Read.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatalf("journal_mode: %v", err)
	}
	if !strings.EqualFold(journal, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journal)
	}
}

func TestConnectionPragmaAppliesToPooledConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dsn-pragma.db")
	dsn := "file:" + filepath.ToSlash(path) + "?mode=rwc&_pragma=foreign_keys(0)"
	p := newTestProvider(t, Config{DSN: dsn, WAL: true, BusyTimeoutMS: 4321, MaxWriteOpenConns: 1, MaxWriteIdleConns: 1, MaxReadOpenConns: 1, MaxReadIdleConns: 1})
	ctx := context.Background()
	var fk int
	if err := p.Read.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil {
		t.Fatalf("foreign_keys: %v", err)
	}
	if fk != 0 {
		t.Fatalf("foreign_keys = %d, want DSN override 0", fk)
	}
}

func TestWriteCoalescerRequeuesOnBusyAndFlushesLater(t *testing.T) {
	path := filepath.Join(t.TempDir(), "coalesce-requeue.db")
	p1 := newTestProvider(t, Config{
		DSN: path, WAL: true, BusyTimeoutMS: 30,
		MaxWriteOpenConns: 1, MaxWriteIdleConns: 1, MaxReadOpenConns: 1, MaxReadIdleConns: 1,
		CoalesceFlushMS: 20,
	})
	if _, err := p1.Write.Exec(`CREATE TABLE kv (k TEXT PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	holder, err := NewProvider(Config{DSN: path, WAL: false, BusyTimeoutMS: 30, MaxWriteOpenConns: 1, MaxWriteIdleConns: 1})
	if err != nil {
		t.Fatalf("holder provider: %v", err)
	}
	defer holder.Close()
	conn, err := holder.Write.Conn(context.Background())
	if err != nil {
		t.Fatalf("holder conn: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("holder begin: %v", err)
	}
	p1.Coalesce.Set("k1", `INSERT INTO kv (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, "k1", "first")
	deadline := time.Now().Add(2 * time.Second)
	var requeued uint64
	for time.Now().Before(deadline) {
		_, _, _, requeued = p1.Coalesce.stats()
		if requeued > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if requeued == 0 {
		t.Fatalf("expected busy flush to requeue entries, pending=%d", p1.Coalesce.PendingCount())
	}
	if _, err := conn.ExecContext(context.Background(), "COMMIT"); err != nil {
		t.Fatalf("holder commit: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var v string
		err := p1.Read.QueryRow(`SELECT v FROM kv WHERE k = 'k1'`).Scan(&v)
		if err == nil && v == "first" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("coalesced row was not flushed after the lock was released")
}

func TestWriteCoalescerDropsAfterBoundedRetries(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_ = db.Close()
	wc := NewWriteCoalescer(db, WriteCoalescerConfig{FlushIntervalMS: 10, MaxRetries: 2})
	defer wc.Close()
	wc.Set("k", "UPDATE t SET v = ? WHERE id = 1", "v")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, _, dropped, _ := wc.stats()
		if dropped >= 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	pending, flushed, dropped, requeued := wc.stats()
	t.Fatalf("expected dropped entries after bounded retries, pending=%d flushed=%d dropped=%d requeued=%d", pending, flushed, dropped, requeued)
}

func TestWriteCoalescerCloseDropsStrandedPendingAndRejectsLaterWrites(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_ = db.Close()
	// Long flush interval + high retry budget: only the Close final flush runs,
	// and its failure (closed DB) requeues the entry unless Close drops it.
	wc := NewWriteCoalescer(db, WriteCoalescerConfig{FlushIntervalMS: 60000, MaxRetries: 1000})
	wc.Set("k", "UPDATE t SET v = ? WHERE id = 1", "v")
	wc.Close()
	pending, _, dropped, requeued := wc.stats()
	if pending != 0 {
		t.Fatalf("pending after Close = %d, want 0 (dropped=%d requeued=%d)", pending, dropped, requeued)
	}
	if requeued == 0 || dropped == 0 {
		t.Fatalf("expected failed final flush requeue then drop, requeued=%d dropped=%d", requeued, dropped)
	}
	// A write after Close is rejected and counted as dropped.
	wc.Set("k", "UPDATE t SET v = ? WHERE id = 1", "late")
	_, _, droppedAfter, _ := wc.stats()
	if droppedAfter != dropped+1 {
		t.Fatalf("late write dropped = %d, want %d", droppedAfter, dropped+1)
	}
	wc.Close() // sequential Close stays idempotent
}

func TestWriteCoalescerCloseIsConcurrencySafe(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	_ = db.Close()
	wc := NewWriteCoalescer(db, WriteCoalescerConfig{FlushIntervalMS: 60000})
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			wc.Close()
		}()
	}
	close(start)
	wg.Wait()
}

var (
	coalesceBlockRegisterOnce sync.Once
	coalesceBlockRegisterErr  error
	coalesceBlockStateMu      sync.Mutex
	coalesceBlockStarted      chan struct{}
	coalesceBlockRelease      chan struct{}
)

// registerCoalesceBlockFunction installs a SQLite scalar function that
// blocks inside the coalescer flush until the test closes the release
// channel, so a periodic flush can be held in flight deterministically.
func registerCoalesceBlockFunction(t *testing.T) {
	t.Helper()
	coalesceBlockRegisterOnce.Do(func() {
		coalesceBlockRegisterErr = sqlite.RegisterScalarFunction("maclaw_test_block_flush", 0,
			func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
				coalesceBlockStateMu.Lock()
				started := coalesceBlockStarted
				release := coalesceBlockRelease
				coalesceBlockStateMu.Unlock()
				if started != nil {
					select {
					case started <- struct{}{}:
					default:
					}
				}
				if release != nil {
					<-release
				}
				return int64(1), nil
			})
	})
	if coalesceBlockRegisterErr != nil {
		t.Fatalf("register scalar function: %v", coalesceBlockRegisterErr)
	}
}

func TestWriteCoalescerCloseDoesNotCancelInflightFlush(t *testing.T) {
	registerCoalesceBlockFunction(t)
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	coalesceBlockStateMu.Lock()
	coalesceBlockStarted = started
	coalesceBlockRelease = release
	coalesceBlockStateMu.Unlock()
	t.Cleanup(func() {
		coalesceBlockStateMu.Lock()
		coalesceBlockStarted = nil
		coalesceBlockRelease = nil
		coalesceBlockStateMu.Unlock()
	})
	dbPath := filepath.Join(t.TempDir(), "coalesce-close.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+"?_pragma=busy_timeout(3000)")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE slow_coalesce (id INTEGER PRIMARY KEY, total INTEGER)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	wc := NewWriteCoalescer(db, WriteCoalescerConfig{FlushIntervalMS: 10, FlushTimeoutMS: 10000, MaxRetries: 1})
	wc.Set("slow", `INSERT INTO slow_coalesce (id, total) SELECT 1, maclaw_test_block_flush()`)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("periodic flush did not reach the blocking statement")
	}
	closed := make(chan struct{})
	go func() {
		wc.Close()
		close(closed)
	}()
	// Give Close time to run its stop path while the flush is still blocked:
	// the old implementation canceled the in-flight flush context here, which
	// requeued the entry and consumed the only retry.
	time.Sleep(50 * time.Millisecond)
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the in-flight flush was released")
	}
	pending, flushed, dropped, requeued := wc.stats()
	if requeued != 0 || dropped != 0 || pending != 0 || flushed != 1 || wc.failures.Load() != 0 {
		t.Fatalf("inflight flush disturbed by Close: pending=%d flushed=%d dropped=%d requeued=%d failures=%d",
			pending, flushed, dropped, requeued, wc.failures.Load())
	}
	var total int
	if err := db.QueryRow(`SELECT total FROM slow_coalesce WHERE id = 1`).Scan(&total); err != nil {
		t.Fatalf("select flushed row: %v", err)
	}
	if total != 1 {
		t.Fatalf("total = %d, want 1", total)
	}
}

func TestWriteBatcherIsolatesConstraintFailure(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true, BatchFlushMS: 5, BusyTimeoutMS: 3000})
	ctx := context.Background()
	if _, err := p.Write.ExecContext(ctx, `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := p.Write.ExecContext(ctx, `INSERT INTO t (id, v) VALUES (1, 'seed')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	errs := p.Batch.ExecBatch(ctx, []Stmt{
		{Query: `INSERT INTO t (id, v) VALUES (?, ?)`, Args: []any{2, "two"}},
		{Query: `INSERT INTO t (id, v) VALUES (?, ?)`, Args: []any{1, "dup"}},
		{Query: `INSERT INTO t (id, v) VALUES (?, ?)`, Args: []any{3, "three"}},
	})
	if len(errs) != 3 {
		t.Fatalf("errs len = %d", len(errs))
	}
	if errs[0] != nil || errs[2] != nil {
		t.Fatalf("healthy statements failed: %v / %v", errs[0], errs[2])
	}
	if errs[1] == nil || !IsConstraint(errs[1]) {
		t.Fatalf("dup insert err = %v, want constraint error", errs[1])
	}
	var n int
	if err := p.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 3 {
		t.Fatalf("row count = %d, want 3 (healthy jobs must land)", n)
	}
	if err := p.Batch.ExecContextKind(ctx, WriteKindBackground, `INSERT INTO t (id, v) VALUES (?, ?)`, 4, "bg"); err != nil {
		t.Fatalf("background write: %v", err)
	}
}

func TestWithImmediateTxRetriesWhileBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy-retry.db")
	p1 := newTestProvider(t, Config{DSN: path, WAL: true, BusyTimeoutMS: 20, MaxWriteOpenConns: 1, MaxWriteIdleConns: 1})
	if _, err := p1.Write.ExecContext(context.Background(), `CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	holder, err := NewProvider(Config{DSN: path, WAL: false, BusyTimeoutMS: 20, MaxWriteOpenConns: 1, MaxWriteIdleConns: 1})
	if err != nil {
		t.Fatalf("holder: %v", err)
	}
	defer holder.Close()
	conn, err := holder.Write.Conn(context.Background())
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	var retries atomic.Uint64
	done := make(chan error, 1)
	go func() {
		done <- withImmediateTx(context.Background(), p1.Write, DefaultTxOptions, nil, &retries, nil, "test", func(tx *sql.Tx) error {
			_, err := tx.ExecContext(context.Background(), `INSERT INTO t (id) VALUES (1)`)
			return err
		})
	}()
	time.Sleep(90 * time.Millisecond)
	if _, err := conn.ExecContext(context.Background(), "COMMIT"); err != nil {
		t.Fatalf("commit: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WithImmediateTx after unlock: %v (retries=%d)", err, retries.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("WithImmediateTx did not return")
	}
	if retries.Load() == 0 {
		t.Fatal("expected at least one busy retry")
	}
	var n int
	if err := p1.Read.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM t`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d err = %v", n, err)
	}
}

func TestRunMigrationsAppliesOnceInOrder(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true})
	ctx := context.Background()
	migs := []Migration{
		{Version: 2, Name: "second", Statements: []string{`CREATE TABLE b (id INTEGER PRIMARY KEY)`}},
		{Version: 1, Name: "first", Statements: []string{`CREATE TABLE a (id INTEGER PRIMARY KEY)`}},
	}
	if err := RunMigrations(ctx, p.Write, "schema_migrations", migs); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if err := RunMigrations(ctx, p.Write, "schema_migrations", migs); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	var n int
	if err := p.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 2 {
		t.Fatalf("applied = %d, want 2", n)
	}
	if _, err := p.Read.ExecContext(ctx, `INSERT INTO a (id) VALUES (1)`); err != nil {
		t.Fatalf("table a missing: %v", err)
	}
	if err := RunMigrations(ctx, p.Write, "bad;drop", nil); err == nil {
		t.Fatal("invalid migration table must be rejected")
	}
}

func TestCheckpointerRunsOnReadPoolAndCounts(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true, CheckpointIntervalSec: 60})
	cp := newCheckpointer(p.Read, Config{WAL: true, CheckpointIntervalSec: 60, CheckpointTruncateEvery: 2}, nil)
	cp.interval = 15 * time.Millisecond
	cp.start()
	time.Sleep(60 * time.Millisecond)
	cp.close()
	if cp.total.Load() == 0 {
		t.Fatal("checkpointer did not tick")
	}
}

func TestProviderStatsExposeCounters(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true, BatchFlushMS: 5, CoalesceFlushMS: 5})
	if _, err := p.Write.ExecContext(context.Background(), `CREATE TABLE s (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := p.Batch.ExecContext(context.Background(), `INSERT INTO s (id, v) VALUES (1, 'a')`); err != nil {
		t.Fatalf("batch: %v", err)
	}
	p.Coalesce.Set("k", `UPDATE s SET v = ? WHERE id = 1`, "b")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := p.Stats()
		if st.BatchFlushed >= 1 && st.CoalesceFlushed >= 1 {
			if st.FormatStats() == "" {
				t.Fatal("empty stats format")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("stats did not update: %+v", p.Stats())
}

func TestWriteBatcherCloseIsConcurrencySafeAndRejectsLaterWrites(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true, BatchFlushMS: 5})
	ctx := context.Background()
	if _, err := p.Write.ExecContext(ctx, `CREATE TABLE bt (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := p.Batch.ExecContext(ctx, `INSERT INTO bt (id, v) VALUES (1, 'before')`); err != nil {
		t.Fatalf("write before close: %v", err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			p.Batch.Close()
		}()
	}
	close(start)
	wg.Wait()
	// Accepted writes are drained and flushed before any Close returns.
	var n int
	if err := p.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM bt WHERE id = 1`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("rows flushed before Close = %d, want 1", n)
	}
	// A write after Close is rejected with the sentinel error.
	if err := p.Batch.ExecContext(ctx, `INSERT INTO bt (id, v) VALUES (2, 'after')`); !errors.Is(err, ErrWriteBatcherClosed) {
		t.Fatalf("write after Close err = %v, want ErrWriteBatcherClosed", err)
	}
}

func TestWriteBatcherConcurrentWritesAndCloseDoNotHang(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true, BatchFlushMS: 2})
	ctx := context.Background()
	if _, err := p.Write.ExecContext(ctx, `CREATE TABLE bc (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		t.Fatalf("create: %v", err)
	}
	var wg sync.WaitGroup
	var rejected atomic.Int64
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				err := p.Batch.ExecContext(writeCtx, `INSERT INTO bc (id, v) VALUES (?, ?)`, id*1000+i, "x")
				cancel()
				if err == nil {
					continue
				}
				if errors.Is(err, ErrWriteBatcherClosed) {
					rejected.Add(1)
					continue
				}
				t.Errorf("write %d/%d: unexpected error after Close race: %v", id, i, err)
				return
			}
		}(w)
	}
	time.Sleep(5 * time.Millisecond)
	p.Batch.Close()
	wg.Wait()
	if rejected.Load() == 0 {
		t.Fatal("expected at least one write to be rejected after Close")
	}
}

func TestCheckpointerCloseIsConcurrencySafe(t *testing.T) {
	p := newTestProvider(t, Config{WAL: true, CheckpointIntervalSec: 3600})
	cp := newCheckpointer(p.Read, Config{WAL: true, CheckpointIntervalSec: 3600}, nil)
	cp.start()
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			cp.close()
		}()
	}
	close(start)
	wg.Wait()
	cp.close()
}
