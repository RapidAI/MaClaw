package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

func TestDesktopRestartNoticePostsStableKey(t *testing.T) {
	svc, c := commitmentSayTestService(t, map[string]string{"hub_tenant_id": "hub_t", "hub_user_id": "hub_u"})
	var bodies []map[string]any
	desktopRemoteAssign = func(_ context.Context, path string, body map[string]any) (map[string]any, error) {
		if path != "/api/v1/desktop-services/say" {
			t.Fatalf("path=%s", path)
		}
		bodies = append(bodies, body)
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteAssign = nil }()

	run := agentservice.Run{ID: "run_x", TenantID: c.TenantID, UserID: c.UserID, InstanceID: c.BotID}
	if err := desktopRestartNoticeSay(context.Background(), svc, run, 1, "服务刚重启，这项任务接着做。"); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 1 {
		t.Fatalf("posts=%d", len(bodies))
	}
	b := bodies[0]
	if b["tenant_id"] != "hub_t" || b["user_id"] != "hub_u" || b["instance_id"] != c.BotID {
		t.Fatalf("body=%#v", b)
	}
	if b["text"] != "服务刚重启，这项任务接着做。" || b["message_kind"] != "outcome" {
		t.Fatalf("body=%#v", b)
	}
	key, _ := b["key"].(string)
	if !strings.HasPrefix(key, "restart-notice:run_x:1:") {
		t.Fatalf("key=%q", key)
	}
	if key != restartNoticeKey("run_x", 1, "服务刚重启，这项任务接着做。") {
		t.Fatalf("key=%q", key)
	}
}

// The chat key mirrors the session-side dedup identity (run, attempt, text):
// the same line twice is one bubble, a later interruption of the same run
// gets its own line.
func TestDesktopRestartNoticeKeyMirrorsTheSessionDedupIdentity(t *testing.T) {
	text := "服务刚重启，这项任务接着做。"
	first := restartNoticeKey("run_x", 1, text)
	if first != restartNoticeKey("run_x", 1, text) {
		t.Fatal("the same line did not keep its key")
	}
	if first == restartNoticeKey("run_x", 2, text) {
		t.Fatal("a later interruption reused the first line's key")
	}
	if first == restartNoticeKey("run_x", 1, "服务刚重启，这项任务没丢。要我接着做的话说一声。") {
		t.Fatal("another line reused the same key")
	}
	// Two tasks interrupted by the same restart are two events: they must
	// not collapse into one bubble because of the key.
	if first == restartNoticeKey("run_y", 1, text) {
		t.Fatal("another run reused the same key")
	}
}

// Hub refuses a line the person already read. That is a finished notice,
// not a failed delivery, so it must not be retried as one.
func TestDesktopRestartNoticeToleratesTheHubSayingAlreadySaid(t *testing.T) {
	svc, c := commitmentSayTestService(t, map[string]string{"hub_tenant_id": "hub_t", "hub_user_id": "hub_u"})
	calls := 0
	desktopRemoteAssign = func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
		calls++
		return nil, &desktopAPIError{Status: 409, Code: "ALREADY_SAID", Msg: "ALREADY_SAID by bot"}
	}
	defer func() { desktopRemoteAssign = nil }()

	run := agentservice.Run{ID: "run_x", TenantID: c.TenantID, UserID: c.UserID, InstanceID: c.BotID}
	if err := desktopRestartNoticeSay(context.Background(), svc, run, 1, "服务刚重启，这项任务接着做。"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("posts=%d", calls)
	}
}

// A rate-limited line is a real failure, not a finished notice: swallowing
// it would leave the person with nothing and nobody with a reason.
func TestDesktopRestartNoticeKeepsARateLimitAsAFailure(t *testing.T) {
	svc, c := commitmentSayTestService(t, map[string]string{"hub_tenant_id": "hub_t", "hub_user_id": "hub_u"})
	desktopRemoteAssign = func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
		return nil, &desktopAPIError{Status: 429, Code: "RATE_LIMITED", Msg: "too many reports from this MBot; wait a little"}
	}
	defer func() { desktopRemoteAssign = nil }()

	run := agentservice.Run{ID: "run_x", TenantID: c.TenantID, UserID: c.UserID, InstanceID: c.BotID}
	if err := desktopRestartNoticeSay(context.Background(), svc, run, 1, "服务刚重启，这项任务接着做。"); err == nil {
		t.Fatal("a rate-limited notice was swallowed")
	}
}

func TestDesktopRestartNoticeSkipsNonHub(t *testing.T) {
	// A bot with no hub identity has no feed: the notice quietly ends at
	// the durable session record instead of failing the continuation.
	svc, c := commitmentSayTestService(t, nil)
	calls := 0
	desktopRemoteAssign = func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
		calls++
		return map[string]any{"ok": true}, nil
	}
	defer func() { desktopRemoteAssign = nil }()

	run := agentservice.Run{ID: "run_x", TenantID: c.TenantID, UserID: c.UserID, InstanceID: c.BotID}
	if err := desktopRestartNoticeSay(context.Background(), svc, run, 1, "服务刚重启，这项任务接着做。"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("a bot with no hub identity posted %d times", calls)
	}
}
