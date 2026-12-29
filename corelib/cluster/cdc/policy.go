package cdc

import (
	"github.com/RapidAI/CodeClaw/corelib/cluster/wire"
)

// Plane partitions replicated data between cluster-wide metadata and per-shard business tables.
type Plane string

const (
	PlaneGlobal Plane = "global"
	PlaneShard  Plane = "shard"
)

// SyncMode defines how mutations on a table are captured and converged across replicas.
type SyncMode int

const (
	// SyncLocalOnly excludes the table from replication (no triggers installed).
	SyncLocalOnly SyncMode = iota
	// SyncLWW converges concurrent updates via Hybrid Logical Clock Last-Write-Wins.
	SyncLWW
	// SyncAppendOnly replicates immutable rows idempotently by SyncKey / op_uid.
	SyncAppendOnly
	// SyncDelta captures exact numeric column deltas (NEW.col - OLD.col) in pure SQL
	// and applies additive merges idempotently via op_uid.
	SyncDelta
)

func (m SyncMode) String() string {
	switch m {
	case SyncLWW:
		return "lww"
	case SyncAppendOnly:
		return "append_only"
	case SyncDelta:
		return "delta"
	default:
		return "local_only"
	}
}

// Durability selects per-table replication confirmation strength.
type Durability int

const (
	// DurabilityLocal commits locally and replicates asynchronously (default, <2ms).
	DurabilityLocal Durability = iota
	// DurabilityQuorumSync replicates to a shard majority BEFORE local commit (RPO=0, zero ghost commits).
	DurabilityQuorumSync
)

// TableSyncPolicy declares replication behavior for one SQLite table without modifying business repositories.
type TableSyncPolicy struct {
	Table         string
	Plane         Plane
	Mode          SyncMode
	Durability    Durability
	SyncKeyCols   []string // empty => auto-detected PRIMARY KEY columns
	SkipColumns   []string // columns excluded from replicated RowFrames (e.g. local AUTOINCREMENT id/seq)
	IgnoreColumns []string // columns excluded from AFTER UPDATE OF trigger (e.g. last_seen_at)
	DeltaColumns  []string // numeric columns merged additively in SyncDelta mode
	RowFilterSQL  string   // optional Trigger WHEN predicate (e.g. exclude local-only system_settings keys)
}

// AppliedEvent notifies upper-layer caches (e.g. HubCenter routeSnapshot) after a remote commit.
type AppliedEvent struct {
	DBID    string
	Table   string
	SyncKey string
	Op      wire.OpKind
	HLC     wire.HLC
}

// ApplyHook is invoked after a remote batch commits for a matching table.
type ApplyHook func(ev AppliedEvent)

// BlobOffloader optionally offloads columns > threshold into BlobStore as TagBlobRef
// and hydrates them back before SQLite apply.
type BlobOffloader interface {
	PutOffload(namespace string, data []byte) ([32]byte, error)
	GetOffload(namespace string, hash [32]byte) ([]byte, error)
}
