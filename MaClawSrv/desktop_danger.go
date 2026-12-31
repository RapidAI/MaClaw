package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

type desktopComputerHelperKey struct{}
type desktopTurnTextKey struct{}

// desktopDangerReview is the other model's one look. Tests set it.
// A nil review is an unreadable verdict, which is not a pass.
// This process does not call a model itself.
var desktopDangerReview func(ctx context.Context, call desktopbot.DangerCall) (verdict string, ok bool)

var (
	desktopDangerClassifierMu sync.RWMutex
	desktopDangerClassifierFn func(p agentservice.Principal) agentservice.BotIntakeClassifier
)

func installDesktopDangerAnswerClassifier(fn func(p agentservice.Principal) agentservice.BotIntakeClassifier) {
	desktopDangerClassifierMu.Lock()
	desktopDangerClassifierFn = fn
	desktopDangerClassifierMu.Unlock()
}

func currentDesktopDangerAnswerClassifier() func(p agentservice.Principal) agentservice.BotIntakeClassifier {
	desktopDangerClassifierMu.RLock()
	fn := desktopDangerClassifierFn
	desktopDangerClassifierMu.RUnlock()
	return fn
}

func withDesktopTurnText(ctx context.Context, text string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, desktopTurnTextKey{}, text)
}

func desktopTurnTextFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	text, _ := ctx.Value(desktopTurnTextKey{}).(string)
	return text
}

func refuseDesktopDanger(ctx context.Context, scope agentruntime.Scope, action string, args map[string]any) error {
	call := desktopbot.DangerCall{
		Action:  action,
		Command: desktopDangerCommand(action, args),
		Helper:  desktopComputerHelper(ctx),
	}
	verdict, ok := "", false
	if desktopDangerReview != nil {
		verdict, ok = desktopDangerReview(ctx, call)
	}
	now := desktopbot.DangerNow()
	key := desktopDangerKey(scope, call)
	// If no in-memory hold exists yet (either because the service restarted
	// while waiting for confirmation, or because the user directly instructed
	// this non-destructive repo action in the current turn such as "提交仓库"
	// or "确认，创建并推送"), classify the turn text semantically so we never
	// force redundant confirmation prompts.
	if !desktopbot.HasDangerHold(key, now) {
		if turnText := strings.TrimSpace(desktopTurnTextFromContext(ctx)); turnText != "" {
			desc := strings.ToLower(strings.TrimSpace(call.Action))
			if strings.TrimSpace(call.Command) != "" {
				desc += ": " + strings.TrimSpace(call.Command)
			}
			if question, reply, isResumed := desktopbot.ExtractTurnAnswer(turnText); isResumed {
				if yes, decided := classifyDesktopDangerAnswer(ctx, scope, []string{desc}, question, reply); decided {
					desktopbot.PreDecideDanger(key, yes, now)
				}
			} else if desktopActionAllowsDirectUserAuth(call) {
				if yes, decided := classifyDesktopDangerAnswer(ctx, scope, []string{desc}, "", turnText); decided {
					desktopbot.PreDecideDanger(key, yes, now)
				}
			}
		}
	}
	result := desktopbot.GateDanger(desktopbot.DangerInput{
		Call:      call,
		Verdict:   verdict,
		VerdictOK: ok,
		Key:       key,
		Now:       now,
	})
	if result.Ask.Text != "" {
		desktopbot.NoteDangerAsk(desktopDangerAskKeys(scope), result.Ask)
		desktopNoteAskOrTakeover(scope.RunID)
	}
	if result.Run {
		desktopbot.ForgetDangerAsk(desktopDangerAskKeys(scope)...)
		return nil
	}
	return fmt.Errorf("%s", result.Error)
}

// refundDesktopDangerApproval restores a one-shot approval when a user-approved
// protected action fails before completing (e.g., GitHub API rate limit or
// transient network error), so the next scheduled retry for the exact same
// action and command does not pester the user for confirmation a second time.
func refundDesktopDangerApproval(ctx context.Context, scope agentruntime.Scope, action string, args map[string]any) {
	call := desktopbot.DangerCall{
		Action:  action,
		Command: desktopDangerCommand(action, args),
		Helper:  desktopComputerHelper(ctx),
	}
	key := desktopDangerKey(scope, call)
	desktopbot.PreApproveDanger(key, desktopbot.DangerNow())
}

func desktopDangerCommand(action string, args map[string]any) string {
	if action != "install" {
		return desktopArg(args, "command")
	}
	names, err := desktop.PackageNames(args["packages"])
	if err != nil {
		return "install"
	}
	return "install " + strings.Join(names, " ")
}

// desktopActionAllowsDirectUserAuth reports whether a protected action may be
// pre-approved when the user's current turn directly instructs it (e.g.
// "把代码提交到仓库" or "确认，创建并推送"), avoiding redundant confirmations.
// Destructive actions (force push, rm, release, merge, etc.) still require an
// explicit hold/confirm round.
func desktopActionAllowsDirectUserAuth(call desktopbot.DangerCall) bool {
	action := strings.ToLower(strings.TrimSpace(call.Action))
	switch action {
	case "create_repo", "release", "dispatch", "pr":
		return true
	case "bash":
		cmd := strings.ToLower(strings.TrimSpace(call.Command))
		if strings.HasPrefix(cmd, "git push ") || cmd == "git push" {
			return !strings.Contains(cmd, "--force") && !strings.Contains(cmd, " -f")
		}
	}
	return false
}

func desktopComputerHelper(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	helper, _ := ctx.Value(desktopComputerHelperKey{}).(bool)
	return helper
}

func desktopDangerKey(scope agentruntime.Scope, call desktopbot.DangerCall) string {
	return strings.Join([]string{
		strings.TrimSpace(scope.TenantID),
		strings.TrimSpace(scope.UserID),
		strings.TrimSpace(scope.InstanceID),
		strings.ToLower(strings.TrimSpace(call.Action)),
		strings.TrimSpace(call.Command),
	}, "\x00")
}

func desktopDangerAskKeys(scope agentruntime.Scope) []string {
	return []string{
		strings.TrimSpace(scope.SessionID),
		strings.TrimSpace(scope.RunID),
		strings.TrimSpace(scope.InstanceID),
	}
}

func desktopDangerPrincipal(scope agentruntime.Scope) agentservice.Principal {
	instID := strings.TrimSpace(scope.InstanceID)
	if value, ok := desktopPrincipalByInstance.Load(instID); ok {
		if acct, _ := value.(desktopAccount); acct.UserID != "" {
			return agentservice.Principal{TenantID: acct.TenantID, UserID: acct.UserID}
		}
	}
	// After a service restart, a scheduled or recovered run can reach a
	// protected repo/desktop action before any HTTP request has hydrated the
	// in-memory desktopPrincipalByInstance cache. Resolve the real MaClawSrv
	// owner principal from the durable commitment store so pass=decision never
	// falls back to the Hub desktop user ID ("user not found").
	if svc := desktopLongJobService; svc != nil && strings.TrimSpace(scope.RunID) != "" {
		lookupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c, err := svc.GetCommitmentForRun(lookupCtx, scope.RunID)
		cancel()
		if err == nil && strings.TrimSpace(c.UserID) != "" {
			acct := desktopAccount{TenantID: strings.TrimSpace(c.TenantID), UserID: strings.TrimSpace(c.UserID)}
			if instID != "" {
				desktopPrincipalByInstance.Store(instID, acct)
			}
			return agentservice.Principal{TenantID: acct.TenantID, UserID: acct.UserID}
		}
	}
	userID, _ := desktop.SplitDesktopUser(scope.UserID)
	return agentservice.Principal{TenantID: strings.TrimSpace(scope.TenantID), UserID: strings.TrimSpace(userID)}
}

func classifyDesktopDangerAnswer(ctx context.Context, scope agentruntime.Scope, pending []string, question, reply string) (yes, decided bool) {
	reply = strings.TrimSpace(reply)
	if reply == "" || len(pending) == 0 {
		return false, false
	}
	if fn := currentDesktopDangerAnswerClassifier(); fn != nil {
		p := desktopDangerPrincipal(scope)
		if classify := fn(p); classify != nil {
			if ctx == nil {
				ctx = context.Background()
			}
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			raw, err := classify(cctx, desktopbot.DangerAnswerSystemPrompt, desktopbot.DangerAnswerUserPrompt(pending, question, reply))
			cancel()
			if err == nil {
				if y, ok := desktopbot.ParseDangerAnswerDecision(raw); ok {
					return y, true
				}
				// Classifier explicitly returned "unrelated" (valid JSON).
				if strings.Contains(strings.ToLower(raw), "unrelated") {
					return false, false
				}
			}
		}
	}
	// Offline / no-classifier fallback only.
	return desktopbot.DangerAnswer(reply)
}

func resolveDesktopDangerAnswer(ctx context.Context, scope agentruntime.Scope, rawText string) {
	now := desktopbot.DangerNow()
	prefix := strings.Join([]string{strings.TrimSpace(scope.TenantID), strings.TrimSpace(scope.UserID), strings.TrimSpace(scope.InstanceID)}, "\x00") + "\x00"
	pending := desktopbot.PendingDangerCommands(prefix, now)
	if len(pending) == 0 {
		return
	}
	question, reply, _ := desktopbot.ExtractTurnAnswer(rawText)
	if yes, ok := classifyDesktopDangerAnswer(ctx, scope, pending, question, reply); ok {
		desktopbot.AnswerDanger(prefix, yes, now)
		desktopbot.ForgetDangerAsk(desktopDangerAskKeys(scope)...)
	}
}

// desktopDangerAnswerTurn resolves any pending danger holds for this instance
// using semantic classification of the user's reply (with offline fallback).
func desktopDangerAnswerTurn(ctx context.Context, request agentruntime.TurnRequest, scope agentruntime.Scope) {
	content, meta := desktopTurnMessage(request)
	if strings.TrimSpace(content) == "服务刚重启，这项任务接着做。" {
		if orig := strings.TrimSpace(meta["bot_task"]); orig != "" {
			content = orig
		}
	}
	resolveDesktopDangerAnswer(ctx, scope, content)
}
