package sqlitex

import (
	"context"
	"errors"
	"strings"
	"time"
)

// IsBusy reports whether err is a SQLite SQLITE_BUSY / database-is-locked
// condition. Context cancellation/deadline errors are never busy: retrying
// them would ignore the caller's deadline.
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "context canceled") || strings.Contains(msg, "context deadline exceeded") {
		return false
	}
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_busy_snapshot") ||
		strings.Contains(msg, "specic_busy")
}

// IsConstraint reports whether err is a SQLite constraint violation
// (unique, not null, check, foreign key). These errors are deterministic for
// a given statement, so the batcher isolates them per job instead of retrying
// the whole batch.
func IsConstraint(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "constraint failed") ||
		strings.Contains(msg, "sqlite_constraint") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "not null constraint") ||
		strings.Contains(msg, "foreign key constraint") ||
		strings.Contains(msg, "check constraint")
}

// RetryBusy runs fn and, when it returns a busy error, retries with a short
// exponential backoff (6 attempts, 20ms to 320ms). It is intended for single
// autocommit statements; a multi-statement transaction must rerun the whole
// transaction and should use WithImmediateTx instead.
func RetryBusy(ctx context.Context, fn func() error) error {
	return retryBusyWith(ctx, fn, 6, 20*time.Millisecond, 320*time.Millisecond, nil, "")
}

func retryBusyWith(ctx context.Context, fn func() error, maxAttempts int, base, max time.Duration, hooks Hooks, kind string) error {
	if maxAttempts <= 0 {
		maxAttempts = 6
	}
	if base <= 0 {
		base = 20 * time.Millisecond
	}
	if max <= 0 {
		max = 320 * time.Millisecond
	}
	var err error
	delay := base
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			if err != nil {
				return err
			}
			return ctxErr
		}
		err = fn()
		if err == nil || !IsBusy(err) {
			return err
		}
		if attempt == maxAttempts-1 {
			return err
		}
		if hooks != nil {
			hooks.OnBusyRetry(kind, attempt+1, err)
		}
		if waitErr := sleepContext(ctx, delay); waitErr != nil {
			return err
		}
		delay *= 2
		if delay > max {
			delay = max
		}
	}
	return err
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
