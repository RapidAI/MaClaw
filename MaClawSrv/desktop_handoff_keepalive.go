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

// desktopHandoffWaiting is the wait state the keepalive actually reads. The
// desktopHandoff flag cannot carry it: the settling turn consumes the flag
// into its reply seconds after the handoff is raised, so for the whole
// window in which the person is away from the machine — exactly the window
// the keepalive exists for — the flag map is empty (2026-12-04: a payment
// handoff waited ~10 minutes, not one keepalive shot fired, and the
// display's watcher idle-stopped it with the order page on screen).
// desktopHandoffWaiting is set when the handoff is raised, survives the
// reply, and is re-asserted by the settle whose reply carries the handoff.
// It ends in followDesktopAfterPerson — a browser attach is real desktop
// work, which contradicts the wait's premise — and never on turn settles:
// an unrelated run ending on the same desktop (a longjob watcher's
// take-and-drop) says nothing about the person, and under-clearing destroys
// the scene the keepalive exists to protect. A wait nobody ever answers is
// bounded by the TTL.
var desktopHandoffWaiting sync.Map // handoff key -> time.Time of the wait's first handoff

// desktopHandoffWaitReason is the handoff's attention class, kept so the
// keepalive's takeover retry classifies exactly like the first attempt.
// desktopHandoffTakeoverOK records a successful supervisor takeover begin.
// The retry never fires after one success: a takeover that ended afterwards
// ended because the person came back (or the auto hand-back fired), and
// re-beginning it would fight the hand-back.
var desktopHandoffWaitReason sync.Map // handoff key -> reason string
var desktopHandoffTakeoverOK sync.Map // handoff key -> bool

func desktopHandoffTakeoverBegan(key string) bool {
	v, _ := desktopHandoffTakeoverOK.Load(key)
	ok, _ := v.(bool)
	return ok
}

func desktopHandoffReasonLoad(key string) string {
	v, _ := desktopHandoffWaitReason.Load(key)
	reason, _ := v.(string)
	return reason
}

// clearDesktopHandoffWait drops every per-wait record. The end of a wait
// is a browser attach (followDesktopAfterPerson) or the TTL expiring in
// the keepalive loop.
func clearDesktopHandoffWait(key string) {
	desktopHandoffWaiting.Delete(key)
	desktopHandoffWaitReason.Delete(key)
	desktopHandoffTakeoverOK.Delete(key)
}

// desktopHandoffKeepaliveShot is a var so tests observe the calls.
var desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) {
	// The run id keys the round wake cache: one shared id for every user
	// would hand the first user's cached endpoint to the second user's
	// shot, refreshing the wrong display while the waiting one sleeps.
	scope := agentruntime.Scope{TenantID: tenantID, UserID: userID, InstanceID: instanceID, RunID: "handoff-keepalive\x00" + tenantID + "\x00" + userID}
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
	bgShotCtx := withDesktopBackgroundShot(shotCtx)
	switch {
	case desktopRemoteShot != nil:
		_, _ = desktopRemoteShot(bgShotCtx, tenantID, userID, endpoint.Display, desktop.ShotOptions{})
	case desktopHubClientFromEnv() != nil:
		_, _, _ = desktopHubClientFromEnv().screenshotWith(bgShotCtx, tenantID, userID, endpoint.Display, "", desktop.ShotOptions{})
	}
	// The X11 screenshot refreshes desktopd's host stamp — what the
	// container reaper reads. The display's own activity file is out of
	// reach without side effects (a non-watch bot_state pops the one-shot
	// auto-handback), so the per-display watcher's idle stop is not fought
	// here but prevented: the takeover retry in the keepalive loop keeps
	// takeover.json in place, and a taken-over screen is never idle-stopped.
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
	desktopHandoffWaiting.Range(func(k, v any) bool {
		key, _ := k.(string)
		parts := strings.SplitN(key, "\x00", 3)
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return true
		}
		ttl := desktopKeepaliveTTLFor(parts[0])
		if ttl <= 0 {
			return true // keepalive disabled for this tenant
		}
		if t, yes := v.(time.Time); yes && now.Sub(t) > ttl {
			log.Printf("[handoff-keepalive] expired tenant=%s user=%s age=%dm — desktop left to the reaper", parts[0], parts[1], int(now.Sub(t).Minutes()))
			// An expired wait never fires again; keeping it would only grow
			// the map for the rest of the process lifetime.
			clearDesktopHandoffWait(key)
			return true
		}
		inst := ""
		if len(parts) == 3 {
			inst = parts[2]
		}
		// Reconcile the episode's authority over the scene: a payment wait
		// whose episode is already terminal (scan evidence closed it, the
		// person canceled, abandonment expired it) must not keep the
		// takeover and banner standing — the scene left up reads as "still
		// waiting for you" and pulls the person back in for nothing
		// (2026-12-05, JD bot2). The episode close releases the scene on
		// its own; this loop is the reconciler for every path the close
		// did not cover, firing at most one keepalive tick late.
		if strings.HasPrefix(desktopHandoffReasonLoad(key), "payment") {
			scope := agentruntime.Scope{TenantID: parts[0], UserID: parts[1], InstanceID: inst}
			if episode, ok := desktopPaymentEpisodeFor(scope); ok &&
				episode.State != desktopPaymentAwaitingUser && episode.State != desktopPaymentVerifying {
				log.Printf("[handoff-keepalive] releasing stale payment scene tenant=%s user=%s state=%s", parts[0], parts[1], episode.State)
				desktopReleasePaymentHandoffScene(scope)
				return true
			}
		}
		// A takeover begin that failed at raise time (a desktopd hiccup)
		// leaves the display naked: the watcher idle-stops it ten minutes
		// later and the very page the person was asked to use is gone. The
		// begin is retried here until it lands once — never after one
		// success, because a takeover that ends afterwards ended for the
		// person coming back or the auto hand-back, and re-beginning would
		// fight the hand-back and stretch the walk-away expiry clock. This
		// runs per waiting entry, ahead of the per-owner shot dedup.
		if !desktopHandoffTakeoverBegan(key) {
			beginDesktopHandoffTakeover(parts[0], parts[1], inst, desktopHandoffReasonLoad(key))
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
