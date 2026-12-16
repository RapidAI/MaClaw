package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/llmservice"
)

// LLMBillingBatchRepo commits usage records and proxy billing attempts in one
// SQLite transaction. It exists so concurrent request tails share a single
// fsync instead of paying one transaction per row.
type LLMBillingBatchRepo struct {
	write        *sql.DB
	originNodeID string
}

func NewLLMBillingBatchRepo(p *Provider, originNodeID string) *LLMBillingBatchRepo {
	if p == nil {
		return nil
	}
	return &LLMBillingBatchRepo{write: p.Write, originNodeID: originNodeID}
}

func (r *LLMBillingBatchRepo) WriteBillingBatch(ctx context.Context, usages []*llmservice.TenantUsageRecord, attempts []llmservice.ProxyBillingAttempt) ([]bool, error) {
	if r == nil || r.write == nil {
		return nil, fmt.Errorf("billing batch repository is not configured")
	}
	inserted := make([]bool, len(attempts))
	if len(usages) == 0 && len(attempts) == 0 {
		return inserted, nil
	}
	tx, err := r.write.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin billing batch: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	for _, record := range usages {
		if record == nil {
			continue
		}
		if err := insertUsageRecord(ctx, tx, record, r.originNodeID); err != nil {
			return nil, fmt.Errorf("insert usage record: %w", err)
		}
	}
	for i, attempt := range attempts {
		ok, err := insertProxyBillingAttempt(ctx, tx, attempt)
		if err != nil {
			return nil, err
		}
		inserted[i] = ok
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit billing batch: %w", err)
	}
	committed = true
	return inserted, nil
}
