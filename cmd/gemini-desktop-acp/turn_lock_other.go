//go:build !windows && !darwin

package main

import "context"

// defaultTurnLockName is empty outside Windows: the desktop driver is a stub
// there, so there is no shared window to serialise.
const defaultTurnLockName = ""

// acquireTurnLock is a no-op on non-Windows platforms.
func acquireTurnLock(ctx context.Context, name string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return func() {}, nil
}
