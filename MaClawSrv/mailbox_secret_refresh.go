package main

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// mailboxSecretRefreshEvery is how often the runtime looks for a mailbox
// login that is about to run out. A browser login's access token lives
// about an hour, so the loop renews it while the account still works.
const mailboxSecretRefreshEvery = 2 * time.Minute

// startMailboxSecretRefresh renews the browser logins in the mailbox secret
// store before their access token expires. A team-wide mailbox grant is a
// snapshot of the person's login, so without this the team's mail access
// stops when the token runs out.
func startMailboxSecretRefresh(ctx context.Context, dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	go func() {
		ticker := time.NewTicker(mailboxSecretRefreshEvery)
		defer ticker.Stop()
		for {
			refreshMailboxSecretsOnce(ctx, dir)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

// mailboxRefreshLogGap is how long the worker waits before it repeats the
// same failure in the log. A runtime that cannot reach the provider would
// otherwise write the same line every round.
const mailboxRefreshLogGap = 10 * time.Minute

// mailboxRefreshLog remembers the last failure so a repeated one is not
// written again right away.
var mailboxRefreshLog struct {
	mu   sync.Mutex
	msg  string
	when time.Time
}

// mailboxRefreshLogDue reports whether this failure should be written to
// the log now.
func mailboxRefreshLogDue(msg string, now time.Time) bool {
	mailboxRefreshLog.mu.Lock()
	defer mailboxRefreshLog.mu.Unlock()
	if mailboxRefreshLog.msg == msg && now.Sub(mailboxRefreshLog.when) < mailboxRefreshLogGap {
		return false
	}
	mailboxRefreshLog.msg = msg
	mailboxRefreshLog.when = now
	return true
}

// refreshMailboxSecretsOnce renews every expired mailbox login and reports
// what happened. A failure is never fatal: the next round tries again, and
// a login that cannot be renewed still says so in the log.
func refreshMailboxSecretsOnce(ctx context.Context, dir string) {
	renewed, err := agentservice.RefreshExpiredMailboxSecrets(ctx, dir, time.Now())
	if err != nil {
		msg := err.Error()
		if mailboxRefreshLogDue(msg, time.Now()) {
			srvLog().Warn("mailbox login renewal failed", slog.String("error", msg), slog.Int("renewed", renewed))
		}
		return
	}
	if renewed > 0 {
		srvLog().Info("mailbox logins renewed", slog.Int("count", renewed))
	}
}
