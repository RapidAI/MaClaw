package main

import (
	"context"
	"encoding/json"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/localrelay"
)

// desktopMachineConditionClass is the blocker class for a step that could not
// reach a machine that may come back on its own.
//
// The class names a condition, not a fault of the method: the person's own
// computer was closed or asleep, or a private address on their network could
// not be reached. A duty parked on this waits for the machine and checks
// itself; it does not wait for the person to type.
const desktopMachineConditionClass = "person_machine_unreachable"

// desktopPrivateAddressRe finds an address on the person's own network.
var desktopPrivateAddressRe = regexp.MustCompile(`(?:^|[^0-9])(?:10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}|192\.168\.[0-9]{1,3}\.[0-9]{1,3}|172\.(?:1[6-9]|2[0-9]|3[01])\.[0-9]{1,3}\.[0-9]{1,3})(?:[^0-9]|$)`)

// desktopMachineConditionForStep names the machine condition a failed step
// ran into, or "".
//
// A cloud desktop is a public machine: it can never open 192.168.x.x or
// 10.x on the person's own network by itself. A step that times out on a
// private address therefore says the probe took the wrong route, not that
// the machine at the other end is off — the private network is only
// reachable through the relay in the person's own computer.
//
// (2026-12-13: the Mac mini training probed 192.168.1.155 straight from the
// cloud, read the timeout as "the machine did not answer", and parked the
// task on the person's words while the relay tunnel to that same machine sat
// open on their Windows box.)
func desktopMachineConditionForStep(action, out string) string {
	if strings.TrimSpace(action) != "bash" {
		return ""
	}
	if !desktopPrivateAddressRe.MatchString(out) {
		return ""
	}
	low := strings.ToLower(out)
	for _, word := range []string{"timeout", "timed out", "unreachable", "no route", "not reachable", "超时", "不可达"} {
		if strings.Contains(low, word) {
			return desktopMachineConditionClass
		}
	}
	return ""
}

// desktopRecheckMaxAttempts is how many times a duty re-checks a machine
// condition before it asks the person.
//
// The machine may well come back on its own and each check is cheap. But a
// duty that checks forever is a duty nobody is watching, so after a few
// tries the person is asked and the duty waits for their words.
const desktopRecheckMaxAttempts = 4

// desktopRecheckPayload is what a machine-condition check needs to know.
type desktopRecheckPayload struct {
	Blocker    string `json:"blocker"`
	Attempt    string `json:"attempt"`
	InstanceID string `json:"instance_id"`
	TenantID   string `json:"tenant_id"`
	UserID     string `json:"user_id"`
	SessionID  string `json:"session_id"`
}

// installDesktopBlockerRecheckClock handles the machine-condition wakeup.
//
// It is installed last so it sees every wakeup before the other handlers do.
func installDesktopBlockerRecheckClock(svc *agentservice.Service) {
	if svc == nil {
		return
	}
	prev := svc.CommitmentWakeupHandler
	svc.CommitmentWakeupHandler = func(ctx context.Context, c agentservice.Commitment, wakeup agentservice.Wakeup) error {
		if strings.TrimSpace(wakeup.Reason) == agentservice.CommitmentBlockerRecheckReason {
			return desktopHandleBlockerRecheck(ctx, svc, c, wakeup)
		}
		if prev != nil {
			return prev(ctx, c, wakeup)
		}
		return nil
	}
}

// desktopHandleBlockerRecheck re-checks the machine a duty is waiting on.
//
// The check travels the route the work would: the person's own computer,
// through the relay. A check from the cloud desktop would say the opposite
// of the truth, because a cloud machine can never reach a private address.
func desktopHandleBlockerRecheck(ctx context.Context, svc *agentservice.Service, c agentservice.Commitment, wakeup agentservice.Wakeup) error {
	if c.Status != agentservice.CommitmentStatusWaiting || c.WaitReason != agentservice.CommitmentWaitRecheck {
		// The duty moved on (the person answered, or it finished): the
		// check is a no-op.
		return nil
	}
	var payload desktopRecheckPayload
	_ = json.Unmarshal([]byte(wakeup.Payload), &payload)
	attempt := 1
	if n, err := strconv.Atoi(strings.TrimSpace(payload.Attempt)); err == nil && n > 0 {
		attempt = n
	}
	cleared, detail := desktopMachineConditionCleared(ctx, c, payload)
	if cleared {
		log.Printf("[desktop-recheck] machine is back commitment=%s blocker=%s attempt=%d", c.ID, payload.Blocker, attempt)
		return svc.ResumeCommitmentAfterConditionCleared(ctx, c.ID, "刚才那台机器现在能连上了，接着做。")
	}
	if attempt >= desktopRecheckMaxAttempts {
		log.Printf("[desktop-recheck] giving up commitment=%s blocker=%s attempts=%d detail=%s", c.ID, payload.Blocker, attempt, detail)
		return svc.FallbackCommitmentToPerson(ctx, c.ID, "我一直没能连上那台机器（"+detail+"）。你确认一下它开着、和你这台电脑在同一个网段，我就接着做。")
	}
	next := attempt + 1
	payload.Attempt = strconv.Itoa(next)
	body, _ := json.Marshal(payload)
	fireKey := c.ID + ":blocker-recheck:" + strconv.Itoa(next)
	svc.EnsureCommitmentWakeup(ctx, c.ID, fireKey, agentservice.CommitmentBlockerRecheckReason, string(body), time.Now().UTC().Add(desktopRecheckDelay(attempt)))
	return nil
}

// desktopRecheckDelay spaces the checks out: the machine may come back in a
// minute or in an hour, and checking every minute for an hour spends the
// duty's budget on waiting.
func desktopRecheckDelay(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 3 * time.Minute
	case attempt == 2:
		return 8 * time.Minute
	default:
		return 20 * time.Minute
	}
}

// desktopMachineConditionCleared asks the person's own computer whether the
// machine the duty needs is there.
//
// The relay is the only route that can see the person's network, so the
// check asks it. A computer that answers is a machine that may be back; the
// duty continues and finds out for itself.
func desktopMachineConditionCleared(ctx context.Context, c agentservice.Commitment, payload desktopRecheckPayload) (bool, string) {
	scope := agentruntime.Scope{
		TenantID:   c.TenantID,
		UserID:     c.UserID,
		InstanceID: strings.TrimSpace(payload.InstanceID),
		SessionID:  c.SessionID,
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := localRelayCall(rctx, scope, "status", nil); err != nil {
		if localrelay.CodeOf(err) == localrelay.CodeOffline {
			return false, "你的电脑现在还没连上"
		}
		return false, strings.TrimSpace(err.Error())
	}
	return true, ""
}
