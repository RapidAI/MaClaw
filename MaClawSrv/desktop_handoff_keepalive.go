package main

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// desktop_handoff_keepalive.go — keep the scene alive while a handoff waits.
//
// The desktopd reaper stops a container whose host stamp goes idle. A run
// paused at a handoff produces no activity: the person was asked to take
// over and pay (or log in, or pass a captcha), and until they do nothing
// touches the desktop — BOT_BUSY_SECONDS of silence later the display is
// evictable, maxIdle later the reaper stops the container and the exact
// page the person was asked to act on is destroyed (JD bot7, 2026-12-03:
// the order-payment page was gone when the person came back). A screenshot
// is one of the activities that refreshes the desktopd host stamp, so while
// a handoff is pending the host takes one per interval per desktop user —
// the scene the person returns to is the scene they left.
//
// The TTL bounds the cost: a handoff nobody ever answers cannot defeat the
// reaper forever. Past it the desktop sleeps, and the continuation reopens
// whatever page it needs — a cashier session has long expired by then
// anyway.

const desktopHandoffKeepaliveEvery = 90 * time.Second

// desktopHandoffAt mirrors desktopHandoff with the time the handoff was
// posted. A parallel map keeps the boolean value semantics of the original
// untouched for every other reader.
var desktopHandoffAt sync.Map // handoff key -> time.Time

// desktopHandoffKeepaliveShot is a var so tests observe the calls.
var desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) {
	scope := agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID, RunID: "handoff-keepalive"}
	key, err := desktopUserKey(scope)
	if err != nil || key == "" {
		return
	}
	shotCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	endpoint, err := ensureDesktopRound(shotCtx, scope, key, false)
	if err != nil || strings.TrimSpace(endpoint.Display) == "" {
		return
	}
	switch {
	case desktopRemoteShot != nil:
		_, _ = desktopRemoteShot(shotCtx, tenantID, userID, endpoint.Display, desktop.ShotOptions{})
	case desktopHubClientFromEnv() != nil:
		_, _, _ = desktopHubClientFromEnv().screenshotWith(shotCtx, tenantID, userID, endpoint.Display, "", desktop.ShotOptions{})
	}
}

func startDesktopHandoffKeepalive(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(desktopHandoffKeepaliveEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				desktopHandoffKeepaliveOnce(ctx)
			}
		}
	}()
}

// desktopHandoffKeepaliveOnce takes one screenshot per desktop user with a
// pending handoff younger than the TTL. The host stamp is per user, so
// several bots of one person share the single shot.
func desktopHandoffKeepaliveOnce(ctx context.Context) {
	now := time.Now()
	seen := map[string]bool{}
	desktopHandoff.Range(func(k, v any) bool {
		key, _ := k.(string)
		parts := strings.SplitN(key, "\x00", 3)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return true
		}
		ttl := desktopKeepaliveTTLFor(parts[0])
		if ttl <= 0 {
			return true // keepalive disabled for this tenant
		}
		if at, ok := desktopHandoffAt.Load(key); ok {
			if t, yes := at.(time.Time); yes && now.Sub(t) > ttl {
				log.Printf("[handoff-keepalive] expired tenant=%s user=%s age=%dm — desktop left to the reaper", parts[0], parts[1], int(now.Sub(t).Minutes()))
				return true
			}
		}
		owner := parts[0] + "\x00" + parts[1]
		if seen[owner] {
			return true
		}
		seen[owner] = true
		instanceID := ""
		if len(parts) == 3 {
			instanceID = parts[2]
		}
		desktopHandoffKeepaliveShot(ctx, parts[0], parts[1], instanceID)
		return true
	})
}
