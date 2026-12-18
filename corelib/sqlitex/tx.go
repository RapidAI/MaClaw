package sqlitex

import (
	"context"
	"database/sql"
	"math/rand"
	"sync/atomic"
	"time"
)

// TxOptions controls busy retry behavior for WithImmediateTx.
type TxOptions struct {
	// Retries is how many times a busy transaction is retried (default 3).
	Retries int
	// BaseBackoff is the first retry delay (default 50ms).
	BaseBackoff time.Duration
	// MaxBackoff caps the retry delay (default 200ms).
	MaxBackoff time.Duration
}

// DefaultTxOptions retries a busy write transaction 3 times with 50-200ms
// jittered backoff.
var DefaultTxOptions = TxOptions{Retries: 3, BaseBackoff: 50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond}

func (o TxOptions) normalized() TxOptions {
	if o.Retries <= 0 {
		o.Retries = DefaultTxOptions.Retries
	}
	if o.BaseBackoff <= 0 {
		o.BaseBackoff = DefaultTxOptions.BaseBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = DefaultTxOptions.MaxBackoff
	}
	if o.MaxBackoff < o.BaseBackoff {
		o.MaxBackoff = o.BaseBackoff
	}
	return o
}

// WithImmediateTx runs fn in a write transaction on db with busy retry.
//
// The writer pool opened by NewProvider uses "_txlock=immediate", so
// db.BeginTx starts a BEGIN IMMEDIATE transaction. For a database opened
// outside Provider the transaction is whatever BeginTx defaults to; use
// Provider.WithImmediateTx or a DSN carrying _txlock=immediate for the
// immediate locking guarantee. fn must be safe to rerun on retry: a retry
// rolls back the failed attempt and starts over.
func WithImmediateTx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	return withImmediateTx(ctx, db, DefaultTxOptions, nil, nil, nil, "tx", fn)
}

// WithImmediateTxOptions is WithImmediateTx with custom retry options.
func WithImmediateTxOptions(ctx context.Context, db *sql.DB, opts TxOptions, hooks Hooks, fn func(tx *sql.Tx) error) error {
	return withImmediateTx(ctx, db, opts, hooks, nil, nil, "tx", fn)
}

func withImmediateTx(ctx context.Context, db *sql.DB, opts TxOptions, hooks Hooks, retries, failures *atomic.Uint64, kind string, fn func(tx *sql.Tx) error) error {
	if db == nil {
		return sql.ErrConnDone
	}
	if ctx == nil {
		ctx = context.Background()
	}
	o := opts.normalized()
	hooks = hooksOrNop(hooks)
	var lastErr error
	for attempt := 0; attempt <= o.Retries; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if lastErr != nil {
				return lastErr
			}
			return ctxErr
		}
		if attempt > 0 {
			if retries != nil {
				retries.Add(1)
			}
			hooks.OnBusyRetry(kind, attempt, lastErr)
			delay := o.BaseBackoff << (attempt - 1)
			if delay > o.MaxBackoff {
				delay = o.MaxBackoff
			}
			// Jitter in [50%, 100%] of the capped delay.
			jitter := time.Duration(rand.Int63n(int64(delay/2) + 1))
			delay = delay/2 + jitter
			if err := sleepContext(ctx, delay); err != nil {
				return lastErr
			}
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			if IsBusy(err) && attempt < o.Retries {
				lastErr = err
				continue
			}
			if failures != nil && IsBusy(err) {
				failures.Add(1)
			}
			return err
		}
		if err := fn(tx); err != nil {
			_ = tx.Rollback()
			if IsBusy(err) && attempt < o.Retries {
				lastErr = err
				continue
			}
			if failures != nil && IsBusy(err) {
				failures.Add(1)
			}
			return err
		}
		if err := tx.Commit(); err != nil {
			if IsBusy(err) && attempt < o.Retries {
				lastErr = err
				continue
			}
			if failures != nil && IsBusy(err) {
				failures.Add(1)
			}
			return err
		}
		return nil
	}
	if failures != nil && lastErr != nil {
		failures.Add(1)
	}
	return lastErr
}

// ExecImmediate runs a single write statement inside WithImmediateTx.
func ExecImmediate(ctx context.Context, db *sql.DB, query string, args ...any) (sql.Result, error) {
	var res sql.Result
	err := WithImmediateTx(ctx, db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		res = r
		return nil
	})
	return res, err
}

// WithReadTx runs fn inside a read-only transaction on db.
func WithReadTx(ctx context.Context, db *sql.DB, opts *sql.TxOptions, fn func(tx *sql.Tx) error) error {
	if db == nil {
		return sql.ErrConnDone
	}
	if ctx == nil {
		ctx = context.Background()
	}
	txOpts := sql.TxOptions{ReadOnly: true}
	if opts != nil {
		txOpts = *opts
	}
	tx, err := db.BeginTx(ctx, &txOpts)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
