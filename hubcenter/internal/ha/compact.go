package ha

import "github.com/RapidAI/CodeClaw/hubcenter/internal/store"

const (
	// ProtocolVersion is the uniform HubCenter HA replication protocol version
	// (meta-first pull + selective seq fetch, gzip-compressed push, contiguous
	// push cursor fast-forward, and snapshot catch-up). All nodes in the
	// cluster upgrade together.
	ProtocolVersion = 3
	// ProtocolHeader carries ProtocolVersion on HA requests and responses.
	ProtocolHeader = "X-HA-Protocol"
)

// IsAppendOnlyEntity reports entity types whose every op is an independent
// fact. Coalescing or replacing them with a snapshot head would drop data
// (usage and ledger batches). Last-write-wins entities are everything else.
func IsAppendOnlyEntity(entityType string) bool {
	switch entityType {
	case EntityLLMUsageBatch, EntityTokenBankLedgerBatch:
		return true
	default:
		return false
	}
}

// CoalesceOps keeps the last op in the batch for each last-write-wins entity
// and every append-only op. Order follows the surviving ops' sequence, so the
// last surviving op is still the highest seq in the input (nil ops aside).
// A peer that advances its cursor to that seq therefore does not skip a newer
// state. dropped is how many ops were removed.
func CoalesceOps(ops []*store.HASyncOp) (out []*store.HASyncOp, dropped int) {
	if len(ops) < 2 {
		return ops, 0
	}
	latest := make(map[store.HAEntityKey]int, len(ops))
	hasDrop := false
	for i, op := range ops {
		if op == nil {
			hasDrop = true
			continue
		}
		if IsAppendOnlyEntity(op.EntityType) {
			continue
		}
		key := store.HAEntityKey{EntityType: op.EntityType, EntityID: op.EntityID}
		if _, exists := latest[key]; exists {
			hasDrop = true
		}
		latest[key] = i
	}
	if !hasDrop {
		return ops, 0
	}
	out = make([]*store.HASyncOp, 0, len(ops))
	for i, op := range ops {
		if op == nil {
			dropped++
			continue
		}
		if IsAppendOnlyEntity(op.EntityType) {
			out = append(out, op)
			continue
		}
		if latest[store.HAEntityKey{EntityType: op.EntityType, EntityID: op.EntityID}] != i {
			dropped++
			continue
		}
		out = append(out, op)
	}
	return out, dropped
}
