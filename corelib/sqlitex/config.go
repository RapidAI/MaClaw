package sqlitex

import (
	"fmt"
	"strings"
	"time"
)

// Config configures the shared SQLite provider.
//
// Both hub and hubcenter keep max_write_open_conns at 1. The single writer
// serializes SQLite write transactions in-process (the Token Bank money paths
// rely on it); readers use a separate pool. Configuration defaults in
// normalize() are applied to zero values so a zero Config with a DSN works.
type Config struct {
	DSN              string
	WAL              bool
	BusyTimeoutMS    int
	MaxReadOpenConns int
	MaxReadIdleConns int
	// ReportReadOpenConns/ReportReadIdleConns open a separate read-only pool
	// for report and export queries. 0 leaves Provider.Report nil so those
	// repositories fall back to the shared read pool.
	ReportReadOpenConns     int
	ReportReadIdleConns     int
	MaxWriteOpenConns       int
	MaxWriteIdleConns       int
	BatchFlushMS            int
	BatchMaxSize            int
	BatchQueueSize          int
	CoalesceFlushMS         int
	CoalesceMaxBatch        int
	CacheSizeKB             int
	MmapSizeBytes           int64
	CheckpointIntervalSec   int
	CheckpointTruncateEvery int
	IncrementalVacuumPages  int
	AutoVacuum              string
	DisableCheckpointer     bool
	// Hooks receives write-path metrics. Nil uses a no-op implementation.
	Hooks Hooks
	// RequireSingleWriter makes Validate reject any MaxWriteOpenConns != 1.
	// Services that require a serialized writer (hub, hubcenter) set it.
	RequireSingleWriter bool
}

// normalize fills defaults for zero values. It does not mutate the caller's
// Config because Config is passed by value.
func (cfg Config) normalize() Config {
	if cfg.BusyTimeoutMS <= 0 {
		cfg.BusyTimeoutMS = 10000
	}
	if cfg.MaxWriteOpenConns <= 0 {
		cfg.MaxWriteOpenConns = 1
	}
	if cfg.MaxWriteIdleConns <= 0 {
		cfg.MaxWriteIdleConns = 1
	}
	if cfg.MaxReadIdleConns <= 0 && cfg.MaxReadOpenConns > 0 {
		cfg.MaxReadIdleConns = cfg.MaxReadOpenConns
	}
	if cfg.ReportReadIdleConns <= 0 && cfg.ReportReadOpenConns > 0 {
		cfg.ReportReadIdleConns = cfg.ReportReadOpenConns
	}
	if cfg.BatchFlushMS <= 0 {
		cfg.BatchFlushMS = 100
	}
	if cfg.BatchMaxSize <= 0 {
		cfg.BatchMaxSize = 128
	}
	if cfg.BatchQueueSize <= 0 {
		cfg.BatchQueueSize = 4096
	}
	if cfg.CoalesceFlushMS <= 0 {
		cfg.CoalesceFlushMS = 5000
	}
	if cfg.CoalesceMaxBatch <= 0 {
		cfg.CoalesceMaxBatch = 512
	}
	if cfg.CheckpointIntervalSec <= 0 {
		cfg.CheckpointIntervalSec = 60
	}
	if cfg.CheckpointTruncateEvery == 0 {
		cfg.CheckpointTruncateEvery = 10
	}
	cfg.AutoVacuum = strings.ToLower(strings.TrimSpace(cfg.AutoVacuum))
	if cfg.AutoVacuum == "off" {
		cfg.AutoVacuum = ""
	}
	return cfg
}

// Validate checks the configuration after defaults are applied.
func (cfg Config) Validate() error {
	c := cfg.normalize()
	if strings.TrimSpace(c.DSN) == "" {
		return fmt.Errorf("sqlitex: dsn is required")
	}
	switch c.AutoVacuum {
	case "", "none", "full", "incremental":
	default:
		return fmt.Errorf("sqlitex: invalid auto_vacuum mode %q", cfg.AutoVacuum)
	}
	if c.RequireSingleWriter && c.MaxWriteOpenConns != 1 {
		return fmt.Errorf("sqlitex: max_write_open_conns must be 1, got %d", c.MaxWriteOpenConns)
	}
	return nil
}

// MemoryBudgetBytes estimates the per-connection page-cache upper bound:
// every pooled connection applies cache_size (per-connection pragma), so the
// budget is (readers + writer) * CacheSizeKB.
func (cfg Config) MemoryBudgetBytes() int64 {
	c := cfg.normalize()
	if c.CacheSizeKB <= 0 {
		return 0
	}
	readers := c.MaxReadOpenConns
	if readers <= 0 {
		readers = 1
	}
	readers += c.ReportReadOpenConns
	return int64(readers+c.MaxWriteOpenConns) * int64(c.CacheSizeKB) * 1024
}

// CheckpointInterval returns the configured checkpoint cadence with default.
func (cfg Config) checkpointInterval() time.Duration {
	interval := time.Duration(cfg.CheckpointIntervalSec) * time.Second
	if interval <= 0 {
		interval = 60 * time.Second
	}
	return interval
}

// IncrementalVacuumEnabled reports whether the checkpointer should release
// freed pages after a checkpoint.
func (cfg Config) incrementalVacuumEnabled() bool {
	return cfg.IncrementalVacuumPages > 0 && strings.EqualFold(strings.TrimSpace(cfg.AutoVacuum), "incremental")
}
