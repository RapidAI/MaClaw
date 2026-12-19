package sqlitex

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"time"
)

// checkpointer runs PASSIVE WAL checkpoints on the read pool, a TRUNCATE
// checkpoint every CheckpointTruncateEvery ticks, and (optionally) a bounded
// incremental_vacuum to hand freed pages back to the OS. It runs on the read
// pool so it never takes the single writer connection.
type checkpointer struct {
	read             *sql.DB
	interval         time.Duration
	truncateEvery    int
	incremental      bool
	incrementalPages int
	hooks            Hooks

	total  atomic.Uint64
	lastMS atomic.Uint64

	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func newCheckpointer(read *sql.DB, cfg Config, hooks Hooks) *checkpointer {
	return &checkpointer{
		read:             read,
		interval:         cfg.checkpointInterval(),
		truncateEvery:    cfg.CheckpointTruncateEvery,
		incremental:      cfg.incrementalVacuumEnabled(),
		incrementalPages: cfg.IncrementalVacuumPages,
		hooks:            hooksOrNop(hooks),
		stop:             make(chan struct{}),
		done:             make(chan struct{}),
	}
}

func (c *checkpointer) start() {
	go c.run()
}

func (c *checkpointer) close() {
	if c == nil {
		return
	}
	c.closeOnce.Do(func() { close(c.stop) })
	<-c.done
}

func (c *checkpointer) run() {
	defer close(c.done)
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-c.stop:
			return
		case <-ticker.C:
			ticks++
			// PASSIVE moves committed WAL pages into the main file without
			// blocking readers or writers. Every Nth tick tries TRUNCATE so
			// the WAL file itself can shrink; a busy database makes TRUNCATE
			// a no-op and the next tick is PASSIVE again.
			mode := "PASSIVE"
			if c.truncateEvery > 0 && ticks%c.truncateEvery == 0 {
				mode = "TRUNCATE"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			start := time.Now()
			_, _ = c.read.ExecContext(ctx, "PRAGMA wal_checkpoint("+mode+");")
			if c.incremental && c.incrementalPages > 0 {
				// The pragma emits one row per moved page, and the driver
				// only performs the work while the row set is being drained —
				// db.Exec/QueryRow leave it unfinished, so Query + full
				// iteration is required.
				if rows, err := c.read.QueryContext(ctx, incrementalVacuumSQL(c.incrementalPages)); err == nil {
					for rows.Next() {
					}
					_ = rows.Close()
				}
			}
			cancel()
			c.total.Add(1)
			c.lastMS.Store(uint64(time.Since(start).Milliseconds()))
		}
	}
}
