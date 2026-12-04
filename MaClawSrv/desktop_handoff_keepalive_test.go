package main

import (
	"context"
	"testing"
	"time"

	"fmt"
	"sync"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

func isolateKeepaliveConfig(t *testing.T) {
	t.Helper()
	// The wait map is process-global: handoffs wired by unrelated tests in
	// this package must not leak shots into the counting assertions.
	drainDesktopHandoffWaiting()
	t.Cleanup(drainDesktopHandoffWaiting)
	dir := t.TempDir()
	old := desktopKeepaliveFile
	desktopKeepaliveFile = func() string { return dir + "/desktop_keepalive.json" }
	desktopKeepaliveMu.Lock()
	desktopKeepaliveCached = nil
	desktopKeepaliveLoaded = false
	desktopKeepaliveMu.Unlock()
	t.Cleanup(func() {
		desktopKeepaliveFile = old
		desktopKeepaliveMu.Lock()
		desktopKeepaliveCached = nil
		desktopKeepaliveLoaded = false
		desktopKeepaliveMu.Unlock()
	})
}

func TestHandoffKeepaliveShotsPendingHandoff(t *testing.T) {
	isolateKeepaliveConfig(t)
	key := desktopHandoffKey("tenant1", "user1", "inst1")
	desktopHandoffWaiting.Store(key, time.Now())
	defer desktopHandoffWaiting.Delete(key)
	var shots []string
	old := desktopHandoffKeepaliveShot
	desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) {
		shots = append(shots, tenantID+"/"+userID+"/"+instanceID)
	}
	defer func() { desktopHandoffKeepaliveShot = old }()
	desktopHandoffKeepaliveOnce(context.Background())
	if len(shots) != 1 || shots[0] != "tenant1/user1/inst1" {
		t.Fatalf("pending handoff did not get exactly one keepalive shot: %v", shots)
	}
}

func TestHandoffKeepaliveExpiredSkipsTheShot(t *testing.T) {
	isolateKeepaliveConfig(t)
	key := desktopHandoffKey("tenant1", "user1", "inst2")
	desktopHandoffWaiting.Store(key, time.Now().Add(-desktopKeepaliveTTLFor("")-time.Minute))
	defer desktopHandoffWaiting.Delete(key)
	var shots int
	old := desktopHandoffKeepaliveShot
	desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) { shots++ }
	defer func() { desktopHandoffKeepaliveShot = old }()
	desktopHandoffKeepaliveOnce(context.Background())
	if shots != 0 {
		t.Fatalf("expired handoff still kept alive: %d shots", shots)
	}
}

func TestHandoffKeepaliveDedupesPerUser(t *testing.T) {
	isolateKeepaliveConfig(t)
	for _, inst := range []string{"instA", "instB"} {
		key := desktopHandoffKey("tenant1", "user1", inst)
		desktopHandoffWaiting.Store(key, time.Now())
		defer desktopHandoffWaiting.Delete(key)
	}
	var shots int
	old := desktopHandoffKeepaliveShot
	desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) { shots++ }
	defer func() { desktopHandoffKeepaliveShot = old }()
	desktopHandoffKeepaliveOnce(context.Background())
	if shots != 1 {
		t.Fatalf("two handoffs of one user should share one shot, got %d", shots)
	}
}

func TestKeepaliveTTLResolution(t *testing.T) {
	isolateKeepaliveConfig(t)
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 120*time.Minute {
		t.Fatalf("absent config should fall back to 120min, got %v", got)
	}
	value := 45
	if err := storeDesktopKeepaliveConfig(desktopKeepaliveConfig{DefaultMinutes: &value}); err != nil {
		t.Fatal(err)
	}
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 45*time.Minute {
		t.Fatalf("stored default not honored: %v", got)
	}
	if err := storeDesktopKeepaliveConfig(desktopKeepaliveConfig{DefaultMinutes: &value, Tenants: map[string]int{"tenant-x": 30}}); err != nil {
		t.Fatal(err)
	}
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 30*time.Minute {
		t.Fatalf("tenant override not honored: %v", got)
	}
	if got := desktopKeepaliveTTLFor("tenant-y"); got != 45*time.Minute {
		t.Fatalf("other tenants must keep the default: %v", got)
	}
	zero := 0
	if err := storeDesktopKeepaliveConfig(desktopKeepaliveConfig{DefaultMinutes: &zero}); err != nil {
		t.Fatal(err)
	}
	if got := desktopKeepaliveTTLFor("tenant-x"); got != 0 {
		t.Fatalf("zero disables the keepalive: %v", got)
	}
}

// The wait must survive the reply that carries the handoff: the settling
// turn consumes the flag, and the person acts only afterwards — the whole
// window the keepalive exists for (2026-12-04: iterating the flag map meant
// zero shots for the entire wait, and the display idle-stopped at ten
// minutes with the order page on screen).
func TestHandoffWaitingSurvivesTheReplyFlagTake(t *testing.T) {
	key := desktopHandoffKey("tenant1", "user1", "instWait")
	defer desktopHandoffWaiting.Delete(key)
	noteDesktopHandoff("tenant1", "user1", "instWait", "run-paused")
	if _, ok := desktopHandoffWaiting.Load(key); !ok {
		t.Fatal("raising the handoff did not open the wait")
	}
	if !takeDesktopHandoff("tenant1", "user1", "instWait", "run-paused") {
		t.Fatal("the paused run's own settle did not carry its handoff")
	}
	if _, ok := desktopHandoffWaiting.Load(key); !ok {
		t.Fatal("consuming the reply flag ended the wait — the keepalive goes blind for the whole handoff")
	}
}

// An unrelated run settling on the same desktop must NOT end the wait: a
// longjob watcher's take-and-drop says nothing about the person, and
// under-clearing leaves the scene unprotected while they are still away.
func TestHandoffWaitingSurvivesUnrelatedRunSettles(t *testing.T) {
	key := desktopHandoffKey("tenant1", "user1", "instDone")
	defer desktopHandoffWaiting.Delete(key)
	noteDesktopHandoff("tenant1", "user1", "instDone", "run-paused")
	takeDesktopHandoff("tenant1", "user1", "instDone", "run-paused")
	// The continuation raises no handoff of its own: its settle takes nothing.
	if takeDesktopHandoff("tenant1", "user1", "instDone", "run-continuation") {
		t.Fatal("the continuation carried a handoff it never raised")
	}
	if _, ok := desktopHandoffWaiting.Load(key); !ok {
		t.Fatal("an unrelated settle ended the wait — the longjob watcher side door")
	}
}

// The precise end of the wait: the continuation attaches the browser
// again — real desktop activity resuming — whether or not the handoff
// path noted a resume (request_takeover never does).
func TestHandoffWaitingEndsWhenTheBotResumes(t *testing.T) {
	key := desktopHandoffKey("tenant1", "user1", "instResume")
	defer desktopHandoffWaiting.Delete(key)
	scope := agentruntime.Scope{TenantID: "tenant1", UserID: "user1", InstanceID: "instResume", RunID: "run-paused"}
	noteDesktopHandoff("tenant1", "user1", "instResume", "run-paused")
	takeDesktopHandoff("tenant1", "user1", "instResume", "run-paused")
	followDesktopAfterPerson(scope, nil)
	if _, ok := desktopHandoffWaiting.Load(key); ok {
		t.Fatal("the wait outlived the continuation's browser attach")
	}
}

// A handoff re-raised by the continuation itself keeps the wait open
// through both settles; only the resume of the final continuation ends it.
func TestHandoffWaitingReRaisedByContinuation(t *testing.T) {
	key := desktopHandoffKey("tenant1", "user1", "instChain")
	defer desktopHandoffWaiting.Delete(key)
	noteDesktopHandoff("tenant1", "user1", "instChain", "run-paused")
	takeDesktopHandoff("tenant1", "user1", "instChain", "run-paused")
	// The continuation hits the same wall and hands off again.
	noteDesktopHandoff("tenant1", "user1", "instChain", "run-continuation")
	if !takeDesktopHandoff("tenant1", "user1", "instChain", "run-continuation") {
		t.Fatal("the continuation did not carry its own handoff")
	}
	if _, ok := desktopHandoffWaiting.Load(key); !ok {
		t.Fatal("a re-raised handoff lost its wait")
	}
	followDesktopAfterPerson(agentruntime.Scope{TenantID: "tenant1", UserID: "user1", InstanceID: "instChain", RunID: "run-continuation-2"}, nil)
	if _, ok := desktopHandoffWaiting.Load(key); ok {
		t.Fatal("the chained wait outlived the final continuation's attach")
	}
}

// The wait's TTL clock starts at the first handoff, not at a re-raise.
func TestHandoffWaitingKeepsTheFirstHandoffClock(t *testing.T) {
	key := desktopHandoffKey("tenant1", "user1", "instClock")
	defer desktopHandoffWaiting.Delete(key)
	noteDesktopHandoff("tenant1", "user1", "instClock", "run-a")
	first, _ := desktopHandoffWaiting.Load(key)
	time.Sleep(2 * time.Millisecond)
	noteDesktopHandoff("tenant1", "user1", "instClock", "run-a")
	again, _ := desktopHandoffWaiting.Load(key)
	if first != again {
		t.Fatal("re-raising the same wait restarted the TTL clock")
	}
}

// A reasoned handoff on an isolated bot desktop begins the supervisor
// takeover — the mark that actually protects the display while the person
// is away. The payment class is what keeps it up for the payment ceiling.
func TestHandoffBeginsSupervisorTakeoverWithTheReason(t *testing.T) {
	type call struct {
		op     string
		reason string
	}
	var calls []call
	old := desktopRemoteCtl
	desktopRemoteCtl = func(ctx context.Context, tenantID, userID, display string, request map[string]any) (map[string]any, error) {
		op, _ := request["op"].(string)
		reason, _ := request["reason"].(string)
		calls = append(calls, call{op: op, reason: reason})
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteCtl = old }()
	key := desktopHandoffKey("tenant1", desktop.BotDesktopUser("user1", "bot_0123456789abcdef"), "instT")
	defer desktopHandoffWaiting.Delete(key)
	noteDesktopHandoffReason("tenant1", desktop.BotDesktopUser("user1", "bot_0123456789abcdef"), "instT", "payment_confirm", "run-t")
	found := false
	for _, c := range calls {
		if c.op == desktop.CtlTakeoverBegin {
			found = true
			if c.reason != "payment_confirm" {
				t.Fatalf("the takeover reason must be the attention class for the payment ceiling, got %q", c.reason)
			}
		}
	}
	if !found {
		t.Fatal("no takeover_begin reached the supervisor — the display stays unprotected")
	}
}

// The unreasoned compatibility path wires the flags only: production
// handoffs name their reason, and a reasonless test must not fire ctl.
func TestUnreasonedHandoffSkipsTheSupervisorTakeover(t *testing.T) {
	calls := 0
	old := desktopRemoteCtl
	desktopRemoteCtl = func(ctx context.Context, tenantID, userID, display string, request map[string]any) (map[string]any, error) {
		calls++
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteCtl = old }()
	key := desktopHandoffKey("tenant1", desktop.BotDesktopUser("user1", "bot_0123456789abcdef"), "instU")
	defer desktopHandoffWaiting.Delete(key)
	noteDesktopHandoff("tenant1", desktop.BotDesktopUser("user1", "bot_0123456789abcdef"), "instU", "run-u")
	if calls != 0 {
		t.Fatalf("unreasoned handoff fired %d ctl calls", calls)
	}
}

func drainDesktopHandoffWaiting() {
	for _, m := range []*sync.Map{&desktopHandoffWaiting, &desktopHandoffWaitReason, &desktopHandoffTakeoverOK} {
		m.Range(func(k, v any) bool {
			m.Delete(k)
			return true
		})
	}
}

// A model that keeps using the browser after raising its handoff attaches
// again mid-turn and clears the wait. The settle carrying that handoff in
// its reply must re-open the wait, or the reply asks the person to act on
// an unprotected scene.
func TestHandoffWaitingReassertedByTheSettle(t *testing.T) {
	key := desktopHandoffKey("tenant1", "user1", "instViolate")
	defer desktopHandoffWaiting.Delete(key)
	scope := agentruntime.Scope{TenantID: "tenant1", UserID: "user1", InstanceID: "instViolate", RunID: "run-paused"}
	noteDesktopHandoff("tenant1", "user1", "instViolate", "run-paused")
	// The model disobeys "end your turn now" and drives the browser again.
	followDesktopAfterPerson(scope, nil)
	if _, ok := desktopHandoffWaiting.Load(key); ok {
		t.Fatal("the mid-turn attach should have cleared the premature wait")
	}
	if !takeDesktopHandoff("tenant1", "user1", "instViolate", "run-paused") {
		t.Fatal("the settle did not carry the handoff")
	}
	if _, ok := desktopHandoffWaiting.Load(key); !ok {
		t.Fatal("the settle carrying the handoff did not re-open the wait")
	}
}

// A wait whose first takeover begin failed is retried by the keepalive; a
// successful begin is never re-fired — a re-begin would refresh the expiry
// clock and fight the hand-back.
func TestHandoffTakeoverRetriedOnlyUntilItBegins(t *testing.T) {
	isolateKeepaliveConfig(t)
	calls := 0
	fail := true
	old := desktopRemoteCtl
	desktopRemoteCtl = func(ctx context.Context, tenantID, userID, display string, request map[string]any) (map[string]any, error) {
		if op, _ := request["op"].(string); op == desktop.CtlTakeoverBegin {
			calls++
			if fail {
				return nil, fmt.Errorf("desktopd unreachable")
			}
		}
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteCtl = old }()
	oldShot := desktopHandoffKeepaliveShot
	defer func() { desktopHandoffKeepaliveShot = oldShot }()
	desktopHandoffKeepaliveShot = func(ctx context.Context, tenantID, userID, instanceID string) {}
	botUser := desktop.BotDesktopUser("user1", "bot_0123456789abcdef")
	key := desktopHandoffKey("tenant1", botUser, "instR")
	defer clearDesktopHandoffWait(key)
	noteDesktopHandoffReason("tenant1", botUser, "instR", "payment_confirm", "run-r")
	if calls != 1 || desktopHandoffTakeoverBegan(key) {
		t.Fatalf("first begin should fail once and stay unbegun: calls=%d began=%v", calls, desktopHandoffTakeoverBegan(key))
	}
	desktopHandoffKeepaliveOnce(context.Background())
	if calls != 2 {
		t.Fatalf("the wait's retry never fired: calls=%d", calls)
	}
	fail = false
	desktopHandoffKeepaliveOnce(context.Background())
	if calls != 3 || !desktopHandoffTakeoverBegan(key) {
		t.Fatalf("the retry should begin the takeover exactly once: calls=%d began=%v", calls, desktopHandoffTakeoverBegan(key))
	}
	desktopHandoffKeepaliveOnce(context.Background())
	if calls != 3 {
		t.Fatalf("a begun takeover must never be re-begun: calls=%d", calls)
	}
}
