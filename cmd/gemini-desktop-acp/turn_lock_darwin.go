//go:build darwin

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// defaultTurnLockName is the logical name of the cross-process turn lock on
// macOS. Every process that drives the Gemini desktop window (MaClaw's ACP
// child, a bot's MCP server, a manual CLI run) acquires the same flock around a
// turn, so only one of them writes into the shared desktop window at a time.
const defaultTurnLockName = "maclaw-gemini-desktop-acp-turn"

const turnLockFileBase = "maclaw-gemini-desktop-acp.turn.lock"

// acquireTurnLock blocks on an exclusive flock until it is owned or ctx ends.
// The returned function releases the lock. A short polling slice keeps ctx
// cancellation responsive.
func acquireTurnLock(ctx context.Context, name string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if name == "" {
		return func() {}, nil
	}
	lockPath := filepath.Join(os.TempDir(), turnLockFileBase)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		return nil, fmt.Errorf("打开 Gemini 回合锁文件失败: %w", err)
	}
	for {
		flockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if flockErr == nil {
			released := false
			return func() {
				if released {
					return
				}
				released = true
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if flockErr != syscall.EWOULDBLOCK && flockErr != syscall.EAGAIN {
			_ = f.Close()
			return nil, fmt.Errorf("获取 Gemini 回合锁失败: %w", flockErr)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}
