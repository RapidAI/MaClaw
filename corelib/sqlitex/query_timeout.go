package sqlitex

import (
	"context"
	"time"
)

// DefaultQueryTimeout bounds one report/export query so a runaway
// aggregation cannot hold a pooled reader (or the request) forever.
// Callers that already carry an earlier or later deadline keep it.
const DefaultQueryTimeout = 30 * time.Second

// WithQueryTimeout returns ctx bounded by timeout when it has no deadline
// of its own. The returned cancel function is always non-nil.
func WithQueryTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		return context.WithCancel(ctx)
	}
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}
