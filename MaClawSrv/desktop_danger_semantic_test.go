package main

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

func TestSemanticDangerAnswerHandlesNaturalLanguageWithoutKeywords(t *testing.T) {
	prev := currentDesktopDangerAnswerClassifier()
	t.Cleanup(func() { installDesktopDangerAnswerClassifier(prev) })

	var lastPrompt string
	installDesktopDangerAnswerClassifier(func(agentservice.Principal) agentservice.BotIntakeClassifier {
		return func(_ context.Context, _, user string) (string, error) {
			lastPrompt = user
			switch {
			case strings.Contains(user, "干吧"):
				return `{"decision":"approve"}`, nil
			case strings.Contains(user, "算了别建了"):
				return `{"decision":"deny"}`, nil
			default:
				return `{"decision":"unrelated"}`, nil
			}
		}
	})

	scope := agentruntime.Scope{
		TenantID:   "t-sem",
		UserID:     "alice::desk::bot_sem",
		InstanceID: "inst-sem-1",
		RunID:      "run-sem-1",
	}
	args := map[string]any{"command": "znsoftm/angrybird (public)"}

	// 1. First call holds and asks.
	if err := refuseDesktopDanger(context.Background(), scope, "create_repo", args); err == nil {
		t.Fatal("expected initial create_repo to be held")
	}

	// 2. Unrelated message must NOT unlock the hold.
	resolveDesktopDangerAnswer(context.Background(), scope, "顺便查一下明天北京天气")
	if err := refuseDesktopDanger(context.Background(), scope, "create_repo", args); err == nil {
		t.Fatal("unrelated message must not unlock hold")
	}

	// 3. Natural language slang ("干吧", no keyword!) approves via semantic classifier.
	resolveDesktopDangerAnswer(context.Background(), scope, "干吧")
	if !strings.Contains(lastPrompt, "create_repo: znsoftm/angrybird (public)") {
		t.Fatalf("classifier prompt missing pending action:\n%s", lastPrompt)
	}
	if err := refuseDesktopDanger(context.Background(), scope, "create_repo", args); err != nil {
		t.Fatalf("expected semantic approval to unlock create_repo, got %v", err)
	}

	// 4. Post-restart resilience: no in-memory hold exists for a new instance,
	//    but a resumed question_answered turn semantically approves and runs
	//    without asking the user a second time.
	restartedScope := agentruntime.Scope{
		TenantID:   "t-sem",
		UserID:     "alice::desk::bot_sem_restart",
		InstanceID: "inst-sem-restart",
		RunID:      "run-sem-restart",
	}
	resumedText := "[Context hint] The user is answering your previous clarification question.\nAssistant question: 现在在 znsoftm 下建 public 仓库 angrybird 吗？\nUser answer: 干吧"
	ctx := withDesktopTurnText(context.Background(), resumedText)
	if err := refuseDesktopDanger(ctx, restartedScope, "create_repo", args); err != nil {
		t.Fatalf("expected post-restart semantic approval to pass without double-asking, got %v", err)
	}

	// 4b. Post-restart semantic denial must return DangerDeclinedError directly
	//     instead of re-asking the user.
	restartedDenyScope := agentruntime.Scope{
		TenantID:   "t-sem",
		UserID:     "alice::desk::bot_sem_restart_deny",
		InstanceID: "inst-sem-restart-deny",
		RunID:      "run-sem-restart-deny",
	}
	resumedDeny := "[Context hint] The user is answering your previous clarification question.\nAssistant question: 现在在 znsoftm 下建 public 仓库 angrybird 吗？\nUser answer: 算了别建了"
	denyCtx := withDesktopTurnText(context.Background(), resumedDeny)
	if err := refuseDesktopDanger(denyCtx, restartedDenyScope, "create_repo", args); err == nil || !strings.Contains(err.Error(), desktopbot.DangerDeclinedError) {
		t.Fatalf("expected post-restart semantic denial to return DangerDeclinedError, got %v", err)
	}

	// 5. Semantic denial blocks the action with DangerDeclinedError.
	denyScope := agentruntime.Scope{
		TenantID:   "t-sem",
		UserID:     "alice::desk::bot_sem_deny",
		InstanceID: "inst-sem-deny",
		RunID:      "run-sem-deny",
	}
	_ = refuseDesktopDanger(context.Background(), denyScope, "create_repo", args)
	resolveDesktopDangerAnswer(context.Background(), denyScope, "算了别建了")
	if err := refuseDesktopDanger(context.Background(), denyScope, "create_repo", args); err == nil || !strings.Contains(err.Error(), desktopbot.DangerDeclinedError) {
		t.Fatalf("expected DangerDeclinedError, got %v", err)
	}

	// 6. Direct user instruction ("确认，创建并推送") pre-approves a non-force
	//    git push immediately with zero redundant confirmation, while force
	//    push still stops and asks.
	directPushScope := agentruntime.Scope{
		TenantID:   "t-sem",
		UserID:     "alice::desk::bot_sem_push",
		InstanceID: "inst-sem-push",
		RunID:      "run-sem-push",
	}
	directCtx := withDesktopTurnText(context.Background(), "确认，创建并推送，干吧")
	if err := refuseDesktopDanger(directCtx, directPushScope, "bash", map[string]any{"command": "git push origin main"}); err != nil {
		t.Fatalf("expected direct user-requested git push to proceed without asking again, got %v", err)
	}
	forceScope := agentruntime.Scope{
		TenantID:   "t-sem",
		UserID:     "alice::desk::bot_sem_force",
		InstanceID: "inst-sem-force",
		RunID:      "run-sem-force",
	}
	if err := refuseDesktopDanger(directCtx, forceScope, "bash", map[string]any{"command": "git push --force origin main"}); err == nil {
		t.Fatal("force push must still require explicit confirmation")
	}

	// 7. Direct user instruction ("自动push并触发发布") also pre-approves
	//    structured repo release immediately without redundant confirmation.
	releaseScope := agentruntime.Scope{
		TenantID:   "t-sem",
		UserID:     "alice::desk::bot_sem_release",
		InstanceID: "inst-sem-release",
		RunID:      "run-sem-release",
	}
	releaseCtx := withDesktopTurnText(context.Background(), "干吧，如果有新的改动，自动push并触发发布")
	if err := refuseDesktopDanger(releaseCtx, releaseScope, "release", map[string]any{"command": "znsoftm/angrybird v1.0.0 @ main"}); err != nil {
		t.Fatalf("expected direct user-requested release to proceed without asking again, got %v", err)
	}
}
