package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/scheduler"
)

func TestDesktopBotDurableCases(t *testing.T) {
	t.Run("deploy_idempotent_key", func(t *testing.T) {
		t.Setenv(desktopHubURLEnv, "")
		t.Setenv(desktopHubTokenEnv, "")
		db := openSrvDurableDB(t)
		scope := agentruntime.Scope{TenantID: "tenant", UserID: "alice", InstanceID: "bot", RunID: "run-1"}
		args := map[string]any{"action": "install", "packages": []any{"curl"}}
		permit, err := desktopEffectPermit(scope, "install", "", args)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := db.RunAuthorized(permit, "", func() (string, error) { return "已安装", nil }); err != nil {
			t.Fatal(err)
		}
		bindDesktopSteps(db)
		t.Cleanup(func() { bindDesktopSteps(nil) })
		opened := 0
		prev := desktopRemoteSession
		desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
			opened++
			return desktopEndpoint{}, context.Canceled
		}
		t.Cleanup(func() { desktopRemoteSession = prev })

		for _, callID := range []string{"call-install", "call-other", ""} {
			ctx := agentruntime.WithToolCallID(context.Background(), callID)
			text, err := operateDesktop(ctx, scope, args)
			if err != nil || text != "已安装" || opened != 0 {
				t.Fatalf("call=%q text=%q err=%v opened=%d", callID, text, err, opened)
			}
		}
	})

	t.Run("semantic_key_replays_despite_new_call_id", func(t *testing.T) {
		t.Setenv(desktopHubURLEnv, "")
		t.Setenv(desktopHubTokenEnv, "")
		db := openSrvDurableDB(t)
		args := map[string]any{"action": "install", "packages": []any{"curl"}}
		semantic := desktopSemanticStepKey("run-semantic", "install", args)
		if semantic == "" {
			t.Fatal("empty semantic key")
		}
		if _, err := db.SaveDesktopStep(desktopbot.Step{RunID: "run-semantic", Number: 1, Tool: "install", Key: semantic, Result: "已安装", Done: true}); err != nil {
			t.Fatal(err)
		}
		bindDesktopSteps(db)
		t.Cleanup(func() { bindDesktopSteps(nil) })
		opened := 0
		prev := desktopRemoteSession
		desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
			opened++
			return desktopEndpoint{}, context.Canceled
		}
		t.Cleanup(func() { desktopRemoteSession = prev })

		ctx := agentruntime.WithToolCallID(context.Background(), "call-new-after-recovery")
		text, err := operateDesktop(ctx, agentruntime.Scope{TenantID: "tenant", UserID: "alice", RunID: "run-semantic"}, args)
		if err != nil || text != "已安装" || opened != 0 {
			t.Fatalf("text=%q err=%v opened=%d", text, err, opened)
		}
	})

	t.Run("mutating_bash_uses_journal_readonly_bash_does_not", func(t *testing.T) {
		t.Setenv(desktopHubURLEnv, "")
		t.Setenv(desktopHubTokenEnv, "")
		db := openSrvDurableDB(t)
		bindDesktopSteps(db)
		t.Cleanup(func() { bindDesktopSteps(nil) })
		prevBash := desktopRemoteBash
		mutatingCalls, readCalls := 0, 0
		desktopRemoteBash = func(_ context.Context, _, _, command string) (string, error) {
			if strings.HasSuffix(command, " touch /tmp/maclaw-effect") {
				mutatingCalls++
			}
			if command == "ls" || strings.HasSuffix(command, "&& ls") {
				readCalls++
			}
			return "ran:" + command, nil
		}
		t.Cleanup(func() { desktopRemoteBash = prevBash })
		scope := agentruntime.Scope{TenantID: "tenant", UserID: "alice", InstanceID: "bash-bot", RunID: "run-bash-effect"}
		turn := agentruntime.TurnRequest{Scope: scope, Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "execute"}}}}
		newMutatingArgs := func() map[string]any { return map[string]any{"action": "bash", "command": "touch /tmp/maclaw-effect"} }
		first, err := (desktopRuntimeModule{}).InvokeTool(agentruntime.WithToolCallID(context.Background(), "call-original"), turn, "desktop", newMutatingArgs())
		if err != nil {
			t.Fatal(err)
		}
		second, err := (desktopRuntimeModule{}).InvokeTool(agentruntime.WithToolCallID(context.Background(), "call-after-recovery"), turn, "desktop", newMutatingArgs())
		if err != nil {
			t.Fatal(err)
		}
		if first == "" || second != first || mutatingCalls != 1 {
			t.Fatalf("mutating first=%q second=%q calls=%d", first, second, mutatingCalls)
		}
		for _, callID := range []string{"call-read-1", "call-read-2"} {
			if _, err := (desktopRuntimeModule{}).InvokeTool(agentruntime.WithToolCallID(context.Background(), callID), turn, "desktop", map[string]any{"action": "bash", "command": "ls"}); err != nil {
				t.Fatal(err)
			}
		}
		if readCalls != 2 {
			t.Fatalf("read-only ls calls=%d, want 2", readCalls)
		}
	})

	t.Run("first_attempt_writes_semantic_key_and_second_call_id_replays", func(t *testing.T) {
		t.Setenv(desktopHubURLEnv, "")
		t.Setenv(desktopHubTokenEnv, "")
		db := openSrvDurableDB(t)
		bindDesktopSteps(db)
		t.Cleanup(func() { bindDesktopSteps(nil) })
		prevSession := desktopRemoteSession
		prevInstall := desktopRemoteInstall
		installCalls := 0
		desktopRemoteSession = func(context.Context, string, string) (desktopEndpoint, error) {
			return desktopEndpoint{CDP: "http://10.0.0.8:19020", Display: ":20"}, nil
		}
		desktopRemoteInstall = func(context.Context, string, string, []string) (string, error) {
			installCalls++
			return "installed: curl", nil
		}
		t.Cleanup(func() {
			desktopRemoteSession = prevSession
			desktopRemoteInstall = prevInstall
			desktopbot.ResetDangerState()
		})
		scope := agentruntime.Scope{TenantID: "tenant", UserID: "alice", InstanceID: "install-bot", RunID: "run-write"}
		turn := agentruntime.TurnRequest{
			Scope: scope,
			Input: agentservice.ExecuteRequest{Message: agentservice.Message{Metadata: map[string]string{"bot_phase": "execute"}}},
		}
		args := map[string]any{"action": "install", "packages": []any{"curl"}}
		first, err := (desktopRuntimeModule{}).InvokeTool(agentruntime.WithToolCallID(context.Background(), "call-original"), turn, "desktop", args)
		if err != nil {
			t.Fatal(err)
		}
		second, err := (desktopRuntimeModule{}).InvokeTool(agentruntime.WithToolCallID(context.Background(), "call-after-recovery"), turn, "desktop", args)
		if err != nil {
			t.Fatal(err)
		}
		if first == "" || second != first || installCalls != 1 {
			t.Fatalf("first=%q second=%q installCalls=%d", first, second, installCalls)
		}
		steps, err := db.ListDesktopSteps("run-write")
		if err != nil || len(steps) != 1 {
			t.Fatalf("steps=%+v err=%v", steps, err)
		}
		if !strings.HasPrefix(steps[0].Key, "desktop-step:v1:run-write:install:") || strings.Contains(steps[0].Key, "call-original") {
			t.Fatalf("journal key is not semantic: %q", steps[0].Key)
		}
	})

	t.Run("email_not_sent_twice", func(t *testing.T) {
		db := openSrvDurableDB(t)
		principal := agentservice.Principal{TenantID: "tenant", UserID: "alice"}
		task := durableDeliveryTask()
		permit, err := scheduledDeliveryPermit(principal, task, "首页开了", "run-mail")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := db.RunAuthorized(permit, "", func() (string, error) { return "首页开了", nil }); err != nil {
			t.Fatal(err)
		}
		bindDesktopSteps(db)
		t.Cleanup(func() { bindDesktopSteps(nil) })
		if err := deliverScheduledTaskResultForRun(nil, principal, task, "首页开了", nil, "run-mail"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("resume_stays_quiet", func(t *testing.T) {
		db := openSrvDurableDB(t)
		bindDesktopSteps(db)
		t.Cleanup(func() { bindDesktopSteps(nil) })
		task := durableDeliveryTask()
		if err := deliverScheduledTaskResultForRun(nil, agentservice.Principal{}, task, "无变化", nil, "run-quiet"); err != nil {
			t.Fatal(err)
		}
		steps, err := db.ListDesktopSteps("run-quiet")
		if err != nil || len(steps) != 0 {
			t.Fatalf("steps=%+v err=%v", steps, err)
		}
		if err := deliverScheduledTaskResultForRun(nil, agentservice.Principal{}, task, "首页开了", nil, "run-quiet"); err == nil {
			t.Fatal("a quiet round was recorded as a delivery")
		}
		plan, err := db.ResumeDesktopRound("run-quiet", "我接着做了")
		if err != nil || plan.Sentence != "" || plan.Start != 1 || plan.Display != "我接着做了" {
			t.Fatalf("plan=%+v err=%v", plan, err)
		}
	})
}

func openSrvDurableDB(t *testing.T) *agentservice.SQLiteStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state", "service.db")
	db, err := agentservice.NewSQLiteStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func durableDeliveryTask() *scheduler.ScheduledTask {
	return &scheduler.ScheduledTask{
		ID: "morning", Name: "morning",
		Delivery: &scheduler.TaskDelivery{
			Enabled: true,
			Channel: scheduler.DeliveryChannelLansenger,
			On:      scheduler.DeliveryOnAlways,
			Targets: []scheduler.DeliveryTarget{{Kind: scheduler.DeliveryKindUser, UserID: "alice"}},
		},
	}
}
