package sqlitex

import (
	"context"
	"path/filepath"
	"testing"
)

func newBenchProvider(b *testing.B, cfg Config) *Provider {
	b.Helper()
	cfg.DSN = filepath.Join(b.TempDir(), "bench.db")
	cfg.WAL = true
	cfg.RequireSingleWriter = true
	p, err := NewProvider(cfg)
	if err != nil {
		b.Fatalf("NewProvider: %v", err)
	}
	b.Cleanup(func() { _ = p.Close() })
	ctx := context.Background()
	if _, err := p.ExecImmediate(ctx, `CREATE TABLE bench_t (id INTEGER PRIMARY KEY, v INTEGER NOT NULL)`); err != nil {
		b.Fatalf("create table: %v", err)
	}
	if _, err := p.ExecImmediate(ctx, `INSERT INTO bench_t (id, v) VALUES (1, 0)`); err != nil {
		b.Fatalf("seed row: %v", err)
	}
	return p
}

func BenchmarkExecImmediateSingleInsert(b *testing.B) {
	p := newBenchProvider(b, Config{
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
		MaxReadOpenConns:  1,
		MaxReadIdleConns:  1,
		BatchMaxSize:      128,
		BatchFlushMS:      5,
	})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := p.ExecImmediate(ctx, `INSERT INTO bench_t (v) VALUES (?)`, i); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWriteBatcherExecBatch32(b *testing.B) {
	p := newBenchProvider(b, Config{
		MaxWriteOpenConns: 1,
		MaxWriteIdleConns: 1,
		MaxReadOpenConns:  1,
		MaxReadIdleConns:  1,
		BatchMaxSize:      32,
		BatchFlushMS:      5,
	})
	ctx := context.Background()
	stmts := make([]Stmt, 32)
	for i := range stmts {
		stmts[i] = Stmt{Query: `UPDATE bench_t SET v = ? WHERE id = 1`, Args: []any{i}}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		errs := p.Batch.ExecBatch(ctx, stmts)
		for j, err := range errs {
			if err != nil {
				b.Fatalf("stmt %d: %v", j, err)
			}
		}
	}
}
