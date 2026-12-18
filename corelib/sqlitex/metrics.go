package sqlitex

import (
	"database/sql"
	"time"
)

// WriteKind classifies write work for queue priority and metrics.
type WriteKind string

const (
	WriteKindInteractive WriteKind = "interactive"
	WriteKindBulk        WriteKind = "bulk"
	WriteKindBackground  WriteKind = "background"
	WriteKindCoalesce    WriteKind = "coalesce"
	WriteKindCheckpoint  WriteKind = "checkpoint"
)

// Hooks receives write-path metrics. Implementations must be safe for
// concurrent use and must not block. All methods are optional in the sense
// that callers should use NopHooks when they do not need metrics.
type Hooks interface {
	OnWrite(kind WriteKind, statements int, d time.Duration, err error)
	OnBusyRetry(kind string, attempt int, err error)
	OnSlowQuery(query string, d time.Duration)
	OnFlush(kind WriteKind, pending int, d time.Duration, err error)
}

// NopHooks is a no-op Hooks implementation.
type NopHooks struct{}

func (NopHooks) OnWrite(WriteKind, int, time.Duration, error) {}
func (NopHooks) OnBusyRetry(string, int, error)               {}
func (NopHooks) OnSlowQuery(string, time.Duration)            {}
func (NopHooks) OnFlush(WriteKind, int, time.Duration, error) {}

func hooksOrNop(h Hooks) Hooks {
	if h == nil {
		return NopHooks{}
	}
	return h
}

// Stats is a point-in-time snapshot of provider internals.
type Stats struct {
	WriteDB, ReadDB sql.DBStats
	// Batch
	BatchQueueDepth, BatchQueueCap int
	BatchFlushed, BatchStatements  uint64
	BatchFailures, BatchRetries    uint64
	// Coalescer
	CoalescePending  int
	CoalesceFlushed  int
	CoalesceDropped  uint64
	CoalesceRequeued uint64
	// Busy retry accounting
	BusyRetries  uint64
	BusyFailures uint64
	// Checkpointer
	CheckpointTotal  uint64
	CheckpointLastMS uint64
}

// SlowQueryThreshold matches the Hooks contract: only queries slower than
// this are reported through OnSlowQuery. Exposed for callers that wrap
// their own reads.
const SlowQueryThreshold = 200 * time.Millisecond
