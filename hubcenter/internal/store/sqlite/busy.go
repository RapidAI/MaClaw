package sqlite

import (
	"context"

	"github.com/RapidAI/CodeClaw/corelib/sqlitex"
)

// IsBusy reports whether err is a SQLite busy/locked error.
func IsBusy(err error) bool { return sqlitex.IsBusy(err) }

// RetryBusy runs fn and retries with a short exponential backoff while it
// returns a busy error. Only single autocommit statements should use this;
// multi-statement transactions belong in WithImmediateTx.
func RetryBusy(ctx context.Context, fn func() error) error { return sqlitex.RetryBusy(ctx, fn) }
