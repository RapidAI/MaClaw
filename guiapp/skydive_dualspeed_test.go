package guiapp

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

func TestSkydiveDualSpeedPeekConsumeAndSnapBack(t *testing.T) {
	skydiveV6Arm(t)
	_, epoch := skydiveRuntimeSnapshot()

	mode, reason := skydivePeekSpeedRoute(skydiveSourceVoice)
	if mode != skydiveSpeedFast || reason != "" {
		t.Fatalf("initial route = (%s, %q), want (fast, \"\")", mode, reason)
	}

	if !skydiveArmSlowRescue(skydiveRescueNoEffect) {
		t.Fatal("expected slow rescue to arm")
	}
	// Partial never consumes or enters slow mode.
	if pm, pr := skydivePeekSpeedRoute(skydiveSourcePartial); pm != skydiveSpeedFast || pr != "" {
		t.Fatalf("partial route = (%s, %q), want (fast, \"\")", pm, pr)
	}
	// Repeated peeks do not consume slowRescueArmed.
	for i := 0; i < 2; i++ {
		if m, r := skydivePeekSpeedRoute(skydiveSourceVoice); m != skydiveSpeedSlow || r != skydiveRescueNoEffect {
			t.Fatalf("peek #%d = (%s, %q), want (slow, %q)", i+1, m, r, skydiveRescueNoEffect)
		}
	}
	// Commit-consume snaps back to fast.
	skydiveConsumeSlowRescue(epoch)
	if m, r := skydivePeekSpeedRoute(skydiveSourceVoice); m != skydiveSpeedFast || r != "" {
		t.Fatalf("after consume route = (%s, %q), want (fast, \"\")", m, r)
	}

	// Second rescue hits the cap after consume.
	if !skydiveArmSlowRescue(skydiveRescueOscillation) {
		t.Fatal("expected second slow rescue to arm")
	}
	skydiveConsumeSlowRescue(epoch)
	if skydiveArmSlowRescue(skydiveRescueRepeatFailed) {
		t.Fatal("third slow rescue in the same round must be refused")
	}
}

func TestSkydiveDualSpeedCancelledCallDoesNotConsumeQuota(t *testing.T) {
	skydiveV6Arm(t)
	skydiveArmSlowRescue(skydiveRescueNoEffect)

	origBatch := skydiveAskModelBatch
	origAsk := skydiveAskModel
	t.Cleanup(func() {
		skydiveAskModelBatch = origBatch
		skydiveAskModel = origAsk
	})
	skydiveAskModel = func(ctx context.Context, a *App, prompt, observeText, image string, visionW, visionH int) (skydiveToolCall, error) {
		return skydiveToolCall{}, context.Canceled
	}

	beat := skydiveTestBeat(t, skydiveSourceVoice)
	ctx := skydiveContextWithRoute(context.Background(), skydiveSpeedSlow, skydiveRescueNoEffect)
	if _, err := skydiveCallModel(beat, ctx, nil, skydiveSourceVoice, "p", "obs", "", 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	skydiveRT.mu.Lock()
	used := skydiveRT.slowRescueUsedInRound
	armed := skydiveRT.slowRescueArmed
	skydiveRT.mu.Unlock()
	if used != 0 || !armed {
		t.Fatalf("canceled call mutated quota: used=%d armed=%t, want used=0 armed=true", used, armed)
	}
}

func TestSkydiveDualSpeedModelTimeoutFloor(t *testing.T) {
	if got := skydiveModelTimeoutForRoute("fast", skydiveSpeedFast, 45*time.Second); got >= 45*time.Second {
		t.Fatalf("fast/fast timeout = %s, want < 45s", got)
	}
	if got := skydiveModelTimeoutForRoute("fast", skydiveSpeedSlow, 45*time.Second); got != 45*time.Second {
		t.Fatalf("fast/slow timeout = %s, want 45s floor", got)
	}
	if got := skydiveModelTimeoutForRoute("slow", skydiveSpeedSlow, 45*time.Second); got != 90*time.Second {
		t.Fatalf("slow/slow timeout = %s, want 90s", got)
	}
}

func TestSkydiveShortPlanDSLAndJSONParsing(t *testing.T) {
	// plan + action DSL
	calls, bad := skydiveParseRowDSL("plan: 先点开菜单再选择导出\nclick 100 200")
	if bad != 0 || len(calls) != 1 {
		t.Fatalf("plan+click bad=%d len=%d", bad, len(calls))
	}
	if calls[0].Plan != "先点开菜单再选择导出" || calls[0].Say != "" {
		t.Fatalf("plan=%q say=%q", calls[0].Plan, calls[0].Say)
	}

	// standalone plan line
	only, bad := skydiveParseRowDSL("plan 第一步点击设置")
	if bad != 0 || len(only) != 1 || only[0].Tool != "none" || only[0].Plan != "第一步点击设置" {
		t.Fatalf("standalone plan got bad=%d calls=%+v", bad, only)
	}

	// lenient mode keeps plan attached to next real action
	lenient := skydiveParseRowDSLLenient("分析一下当前画面。\nplan 打开菜单\nclick 10 20")
	if len(lenient) != 1 || lenient[0].Tool != "computer_click" || lenient[0].Plan != "打开菜单" {
		t.Fatalf("lenient plan got %+v", lenient)
	}

	// JSON plan field + credential redaction
	jsonCalls, failed := skydiveParseActionsWithStatus(`{"tool":"computer_click","x":10,"y":20,"plan":"使用 api_key=sk-1234567890abcdef1234567890 登录"}`)
	if failed || len(jsonCalls) != 1 || jsonCalls[0].Plan == "" {
		t.Fatalf("json plan failed=%t calls=%+v", failed, jsonCalls)
	}
	if strings.Contains(jsonCalls[0].Plan, "sk-1234567890abcdef1234567890") {
		t.Fatalf("plan leaked credential: %q", jsonCalls[0].Plan)
	}
}

func TestSkydiveShortPlanLifecycleAndBudgetIsolation(t *testing.T) {
	now := time.Now()
	origNow := skydiveNowFn
	skydiveNowFn = func() time.Time { return now }
	skydiveRT.mu.Lock()
	skydiveResetDualSpeedLocked()
	skydiveRT.mu.Unlock()
	t.Cleanup(func() {
		skydiveRT.mu.Lock()
		skydiveResetDualSpeedLocked()
		skydiveRT.mu.Unlock()
		skydiveNowFn = origNow
	})

	basePrompt := skydiveRecentBeatsPrompt()
	skydiveSetShortPlan("点开设置，进入网络，点击保存")
	if got := skydiveRecentBeatsPrompt(); got != basePrompt {
		t.Fatalf("short plan leaked into skydiveRecentBeatsPrompt: got %q, want %q", got, basePrompt)
	}
	if block := skydiveShortPlanPromptBlock(); !strings.Contains(block, "点开设置，进入网络，点击保存") {
		t.Fatalf("short plan block missing text: %q", block)
	}

	// 3-step decrement expires the plan.
	skydiveRT.mu.Lock()
	skydiveDecrementShortPlanLocked()
	skydiveDecrementShortPlanLocked()
	skydiveRT.mu.Unlock()
	if skydiveActiveShortPlan() == "" {
		t.Fatal("plan should still be active after 2 decrements")
	}
	skydiveRT.mu.Lock()
	skydiveDecrementShortPlanLocked()
	skydiveRT.mu.Unlock()
	if skydiveActiveShortPlan() != "" {
		t.Fatal("plan should clear after 3rd decrement")
	}

	// TTL expiration.
	skydiveSetShortPlan("临时计划")
	now = now.Add(skydiveShortPlanTTL + time.Second)
	if skydiveActiveShortPlan() != "" {
		t.Fatal("plan should expire after TTL")
	}
}

func TestSkydiveCheckNextSetsShortPlanAndOscillationArmsRescue(t *testing.T) {
	skydiveV6Arm(t)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	beat.checkOscillation = true

	skydiveRT.mu.Lock()
	ag, og, cs := skydiveRT.actorGen, skydiveRT.observeGen, skydiveRT.cancelSeq
	skydiveRT.mu.Unlock()
	beat.cancelSeq = cs

	skydiveConsumeCheckForBeat(nil, beat, `{"done":false,"continue":true,"next":"点击右上角关闭弹窗","say":"继续"}`, false, ag, og)
	if got := skydiveActiveShortPlan(); got != "点击右上角关闭弹窗" {
		t.Fatalf("short plan from verdict.Next = %q, want 点击右上角关闭弹窗", got)
	}
	skydiveRT.mu.Lock()
	armed := skydiveRT.slowRescueArmed
	reason := skydiveRT.slowRescueReason
	pending := skydiveRT.pendingWake
	skydiveRT.mu.Unlock()
	if !armed || reason != skydiveRescueOscillation || !pending {
		t.Fatalf("oscillation continue state = armed:%t reason:%q pending:%t, want true/oscillation/true", armed, reason, pending)
	}
}

func TestSkydiveNoEffectFirstHitArmsRescueWithoutDeadlock(t *testing.T) {
	skydiveV6Arm(t)
	beat := skydiveTestBeat(t, skydiveSourceWake)
	skydiveRT.mu.Lock()
	beat.cancelSeq = skydiveRT.cancelSeq
	skydiveRT.mu.Unlock()
	beat.routeMode = skydiveSpeedFast
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": 10, "y": 20}}

	skydiveEffectRecord(beat, call, "sig1", skydiveEffectUnchanged)
	if !skydiveArmed() {
		t.Fatal("first unchanged must not disarm")
	}
	skydiveRT.mu.Lock()
	armed := skydiveRT.slowRescueArmed
	reason := skydiveRT.slowRescueReason
	pending := skydiveRT.pendingWake
	skydiveRT.mu.Unlock()
	if !armed || reason != skydiveRescueNoEffect || !pending {
		t.Fatalf("first unchanged = armed:%t reason:%q pending:%t, want true/no_effect/true", armed, reason, pending)
	}

	// Second unchanged still disarms.
	beatSlow := skydiveTestBeat(t, skydiveSourceWake)
	beatSlow.routeMode = skydiveSpeedSlow
	skydiveEffectRecord(beatSlow, call, "sig2", skydiveEffectUnchanged)
	if skydiveArmed() {
		t.Fatal("second unchanged must still disarm")
	}
}

func TestSkydiveParseActionsWithStatusPureContract(t *testing.T) {
	if calls, failed := skydiveParseActionsWithStatus("none"); failed || len(calls) != 1 || calls[0].Tool != "none" {
		t.Fatalf("valid none = calls:%+v failed:%t", calls, failed)
	}
	if calls, failed := skydiveParseActionsWithStatus(`{"tool":"none"}`); failed || len(calls) != 1 || calls[0].Tool != "none" {
		t.Fatalf("valid json none = calls:%+v failed:%t", calls, failed)
	}
	if calls, failed := skydiveParseActionsWithStatus("gibberish_verb_xyz 123"); !failed || calls != nil {
		t.Fatalf("bad DSL = calls:%+v failed:%t, want nil/true", calls, failed)
	}
	if calls, failed := skydiveParseActionsWithStatus("{bad json"); !failed || calls != nil {
		t.Fatalf("bad JSON = calls:%+v failed:%t, want nil/true", calls, failed)
	}
	if calls, failed := skydiveParseActionsWithStatus("[{bad}]"); !failed || calls != nil {
		t.Fatalf("bad JSON array = calls:%+v failed:%t, want nil/true", calls, failed)
	}
	// Pure: calling parser must not mutate slowRescueArmed.
	skydiveRT.mu.Lock()
	armed := skydiveRT.slowRescueArmed
	skydiveRT.mu.Unlock()
	if armed {
		t.Fatal("skydiveParseActionsWithStatus must not mutate global rescue state")
	}
}

func TestSkydiveApplySpeedProfileMatrix(t *testing.T) {
	normal := corelib.MaclawLLMConfig{URL: "https://example.com/v1", Model: "gpt-4o", ReasoningEffort: "high"}
	fastNormal := skydiveApplySpeedProfile(normal, "fast", skydiveSpeedFast)
	if fastNormal.ThinkingMode != "disabled" || fastNormal.ReasoningEffort != "none" {
		t.Fatalf("fast normal = mode:%q effort:%q, want disabled/none", fastNormal.ThinkingMode, fastNormal.ReasoningEffort)
	}
	balNormal := skydiveApplySpeedProfile(normal, "balanced", skydiveSpeedFast)
	if balNormal.ThinkingMode != "disabled" || balNormal.ReasoningEffort != "none" {
		t.Fatalf("balanced normal = mode:%q effort:%q, want disabled/none", balNormal.ThinkingMode, balNormal.ReasoningEffort)
	}
	slowSettingFastRoute := skydiveApplySpeedProfile(normal, "slow", skydiveSpeedFast)
	if slowSettingFastRoute.ReasoningEffort != "high" {
		t.Fatalf("slow setting fast route = effort:%q, want high preserved", slowSettingFastRoute.ReasoningEffort)
	}
	slowRescue := skydiveApplySpeedProfile(corelib.MaclawLLMConfig{URL: "https://example.com/v1", Model: "gpt-4o", ReasoningEffort: "low"}, "fast", skydiveSpeedSlow)
	if slowRescue.ReasoningEffort != "medium" {
		t.Fatalf("slow rescue from low = effort:%q, want medium", slowRescue.ReasoningEffort)
	}
	explicitDisabled := skydiveApplySpeedProfile(corelib.MaclawLLMConfig{ThinkingMode: "disabled", ReasoningEffort: "low"}, "fast", skydiveSpeedSlow)
	if explicitDisabled.ThinkingMode != "disabled" {
		t.Fatalf("explicit disabled must be respected, got mode=%q", explicitDisabled.ThinkingMode)
	}
}

func TestSkydiveLLMConfigForRouteRespectsStubAndDoctorNote(t *testing.T) {
	orig := skydiveLLMConfig
	t.Cleanup(func() { skydiveLLMConfig = orig })
	stubCfg := corelib.MaclawLLMConfig{URL: "http://localhost:8000/v1", Model: "SkyCUA-9B", SupportsVision: true}
	skydiveLLMConfig = func(*App) corelib.MaclawLLMConfig { return stubCfg }

	if !skydiveLLMConfigReplaced() {
		t.Fatal("expected skydiveLLMConfigReplaced to detect stub")
	}
	got, dual := skydiveLLMConfigForRoute(&App{}, skydiveSpeedSlow, true)
	if dual || got.Model != "SkyCUA-9B" {
		t.Fatalf("stub bypassed: got=%q dual=%t", got.Model, dual)
	}
	if note := skydiveDualSpeedDoctorNote(&App{}); !strings.Contains(note, "同模型双档推理") {
		t.Fatalf("doctor note = %q", note)
	}
}

func TestSkydiveVoiceParseFallbackDoesInPlaceSlowRescueAndPreservesVoice(t *testing.T) {
	skydiveV6Arm(t)
	_, epoch := skydiveRuntimeSnapshot()

	origObserve := skydiveObserveForWake
	origAsk := skydiveAskModel
	origBatch := skydiveAskModelBatch
	origDispatch := skydiveToolDispatch
	t.Cleanup(func() {
		skydiveObserveForWake = origObserve
		skydiveAskModel = origAsk
		skydiveAskModelBatch = origBatch
		skydiveToolDispatch = origDispatch
	})
	skydiveRT.mu.Lock()
	skydiveRT.partialHas = false
	skydiveRT.voicePendingHas = false
	skydiveRT.voicePartialGen = skydiveRT.partialGen
	skydiveRT.mu.Unlock()

	skydiveObserveForWake = func(window string) (string, string, int, int) {
		return "observed text", "", 0, 0
	}
	// Reset skydiveAskModel to prod so skydiveCallModel takes the batch seam.
	skydiveAskModel = skydiveAskModelProd
	callCount := 0
	var speeds []skydiveSpeedMode
	skydiveAskModelBatch = func(ctx context.Context, a *App, prompt, observeText, image string, visionW, visionH int, reference string) ([]skydiveToolCall, error) {
		callCount++
		route := skydiveRouteFromContext(ctx)
		speeds = append(speeds, route.Mode)
		if callCount == 1 {
			skydiveMarkContextParseFailed(ctx)
			return nil, nil
		}
		return []skydiveToolCall{{Tool: "computer_type", Args: map[string]interface{}{"text": "hello"}, Plan: "直接输入hello"}}, nil
	}
	var dispatched []string
	skydiveToolDispatch = func(call skydiveToolCall) string {
		dispatched = append(dispatched, call.Tool)
		return "typed hello"
	}

	skydiveRunVoiceBeatImpl(nil, epoch, "输入 hello")
	if callCount != 2 {
		t.Fatalf("callCount = %d, want 2 (fast + in-place slow rescue)", callCount)
	}
	if speeds[0] != skydiveSpeedFast || speeds[1] != skydiveSpeedSlow {
		t.Fatalf("speeds = %v, want [fast slow]", speeds)
	}
	if len(dispatched) != 1 || dispatched[0] != "computer_type" {
		t.Fatalf("dispatched = %v, want [computer_type] (voice authority preserved)", dispatched)
	}
	if got := skydiveActiveShortPlan(); got != "直接输入hello" {
		t.Fatalf("short plan = %q, want 直接输入hello", got)
	}
}

func TestSkydiveDualSpeedRollbackSwitchesAndLenientTrailingPlan(t *testing.T) {
	// Lenient DSL attaches trailing plan line to the last real action.
	lenient := skydiveParseRowDSLLenient("先看下页面。\nclick 10 20\nplan 等待弹窗出现")
	if len(lenient) != 1 || lenient[0].Plan != "等待弹窗出现" {
		t.Fatalf("lenient trailing plan = %+v", lenient)
	}

	// MACLAW_SKYDIVE_DUAL_SPEED=off forces fast route and suppresses arming.
	t.Setenv("MACLAW_SKYDIVE_DUAL_SPEED", "off")
	skydiveV6Arm(t)
	if skydiveArmSlowRescue(skydiveRescueNoEffect) {
		t.Fatal("dual speed off must refuse arming slow rescue")
	}
	if m, _ := skydivePeekSpeedRoute(skydiveSourceVoice); m != skydiveSpeedFast {
		t.Fatalf("dual speed off route = %s, want fast", m)
	}
	if note := skydiveDualSpeedDoctorNote(&App{}); note != "" {
		t.Fatalf("dual speed off doctor note = %q, want empty", note)
	}

	// MACLAW_SKYDIVE_SHORT_PLAN=off suppresses storage and prompt block.
	t.Setenv("MACLAW_SKYDIVE_SHORT_PLAN", "off")
	skydiveSetShortPlan("不应写入")
	if skydiveActiveShortPlan() != "" || skydiveShortPlanPromptBlock() != "" {
		t.Fatal("short plan off must suppress storage and prompt block")
	}
}

func TestSkydiveSlowZoomInheritsContextWithoutDoubleQuota(t *testing.T) {
	skydiveV6Arm(t)
	_, epoch := skydiveRuntimeSnapshot()
	skydiveArmSlowRescue(skydiveRescueNoEffect)

	origZoom := skydiveAskModelZoom
	t.Cleanup(func() { skydiveAskModelZoom = origZoom })

	var sawRoute skydiveSpeedMode
	var sawDeadline time.Duration
	skydiveAskModelZoom = func(ctx context.Context, a *App, prompt, observeText, cropImage string, cropW, cropH int) ([]skydiveToolCall, error) {
		sawRoute = skydiveRouteFromContext(ctx).Mode
		if dl, ok := ctx.Deadline(); ok {
			sawDeadline = time.Until(dl)
		}
		return []skydiveToolCall{{Tool: "computer_click", Args: map[string]interface{}{"x": 10, "y": 10}}}, nil
	}

	// Simulate commit-consume from first slow model call returning zoom.
	skydiveConsumeSlowRescue(epoch)
	img := makeSkydivePNG(200, 120)
	ctx := skydiveContextWithRoute(context.Background(), skydiveSpeedSlow, skydiveRescueNoEffect)
	calls, used, err := skydiveResolveZoom(nil, ctx, nil, skydiveSourceVoice, "base", "obs", img, 200, 120, []skydiveToolCall{
		{Tool: "zoom", Args: map[string]interface{}{"center_x": 100, "center_y": 60, "size": "medium"}},
	})
	if err != nil || !used || len(calls) != 1 || calls[0].Tool != "computer_click" {
		t.Fatalf("resolve zoom = calls:%+v used:%t err:%v", calls, used, err)
	}
	if sawRoute != skydiveSpeedSlow {
		t.Fatalf("zoom route = %s, want slow", sawRoute)
	}
	if sawDeadline <= 20*time.Second {
		t.Fatalf("slow zoom deadline = %s, expected wake timeout floor (>=45s)", sawDeadline)
	}
	skydiveRT.mu.Lock()
	quotaUsed := skydiveRT.slowRescueUsedInRound
	skydiveRT.mu.Unlock()
	if quotaUsed != 1 {
		t.Fatalf("slowRescueUsedInRound = %d, want 1 (no double charge on zoom)", quotaUsed)
	}
}

func TestSkydiveRepeatFailedArmsRescueAndSafetyExclusionsStayOff(t *testing.T) {
	skydiveV6Arm(t)
	call := skydiveToolCall{Tool: "computer_click", Args: map[string]interface{}{"x": 30, "y": 40}}
	sig := skydiveActionSig(call)

	// Record two failures so repeat_failed fires.
	skydiveRecordBeatOutcome(skydiveSourceWake, "click", call, "failed", false)
	skydiveRecordBeatOutcome(skydiveSourceWake, "click", call, "failed", false)

	beat := skydiveTestBeat(t, skydiveSourceWake)
	beat.routeMode = skydiveSpeedFast
	if _, ok, _ := skydiveCommitAction(beat, call); ok {
		t.Fatal("expected repeat_failed refusal")
	}
	skydiveRT.mu.Lock()
	armed := skydiveRT.slowRescueArmed
	reason := skydiveRT.slowRescueReason
	skydiveRT.mu.Unlock()
	if !armed || reason != skydiveRescueRepeatFailed || !skydiveRepeatedFailedSig(sig) {
		t.Fatalf("repeat_failed state = armed:%t reason:%q, want true/%s", armed, reason, skydiveRescueRepeatFailed)
	}

	// Safety/environment boundary: protected black frame and scroll boundary
	// never arm slow rescue.
	skydiveRT.mu.Lock()
	skydiveResetDualSpeedLocked()
	skydiveRT.mu.Unlock()
	skydiveEffectRecord(beat, skydiveToolCall{Tool: "computer_scroll", Args: map[string]interface{}{"delta_y": 3}}, "scroll-sig", skydiveEffectUnknown)
	skydiveRT.mu.Lock()
	if skydiveRT.slowRescueArmed {
		skydiveRT.mu.Unlock()
		t.Fatal("unknown/protected effect must never arm slow rescue")
	}
	skydiveRT.mu.Unlock()

	// MACLAW_SKYDIVE_SPEED_EFFORT=off restores skydiveApplyFastReasoningEffort.
	t.Setenv("MACLAW_SKYDIVE_SPEED_EFFORT", "off")
	cfg := corelib.MaclawLLMConfig{URL: "https://example.com/v1", Model: "gpt-4o", ReasoningEffort: "high"}
	got := skydiveApplySpeedProfile(cfg, "fast", skydiveSpeedFast)
	if got.ReasoningEffort != "low" || got.ThinkingMode != "" {
		t.Fatalf("speed effort off = mode:%q effort:%q, want \"\"/low", got.ThinkingMode, got.ReasoningEffort)
	}
}

func TestSkydiveCancelledParseFallbackDoesNotLeakSlowRescueArmed(t *testing.T) {
	skydiveV6Arm(t)
	origAsk := skydiveAskModel
	origBatch := skydiveAskModelBatch
	t.Cleanup(func() {
		skydiveAskModel = origAsk
		skydiveAskModelBatch = origBatch
	})
	skydiveAskModel = skydiveAskModelProd
	skydiveAskModelBatch = func(ctx context.Context, a *App, prompt, observeText, image string, visionW, visionH int, reference string) ([]skydiveToolCall, error) {
		return nil, context.Canceled
	}

	beat := skydiveTestBeat(t, skydiveSourceVoice)
	beat.routeMode = skydiveSpeedFast
	fastCtx := skydiveContextWithRoute(context.Background(), skydiveSpeedFast, "")
	skydiveMarkContextParseFailed(fastCtx)
	buildPrompt := func(m skydiveSpeedMode) string { return "p-" + string(m) }

	_, nextMode, _, gotPrompt, err := skydiveMaybeRescueParseFallback(beat, fastCtx, nil, skydiveSourceVoice, skydiveSpeedFast, "obs", "", 0, 0, buildPrompt, nil, nil)
	if !errors.Is(err, context.Canceled) || nextMode != skydiveSpeedSlow || gotPrompt != "p-slow" {
		t.Fatalf("got mode=%s prompt=%q err=%v, want slow/p-slow/canceled", nextMode, gotPrompt, err)
	}
	skydiveRT.mu.Lock()
	armed := skydiveRT.slowRescueArmed
	used := skydiveRT.slowRescueUsedInRound
	skydiveRT.mu.Unlock()
	if armed || used != 0 {
		t.Fatalf("cancelled in-place parse_fallback leaked state: armed=%t used=%d, want false/0", armed, used)
	}
}

func TestSkydiveLiveMonitoringFixes(t *testing.T) {
	// #1: 429 Credits exhausted is permanent (non-transient) and produces a clear notice.
	quotaErr := errors.New(`HTTP 429: {"data":{"code":14018,"msg":"Credits exhausted"}}`)
	if skydiveIsTransientModelErr(quotaErr) {
		t.Fatal("credits exhausted 429 must not be treated as transient retryable error")
	}
	if !skydiveIsTransientModelErr(errors.New("dial tcp 127.0.0.1:4040: connection reset by peer")) {
		t.Fatal("port 4040 must not false-positive as HTTP 404 permanent error")
	}
	if notice, ok := skydiveIsQuotaOrAuthModelErr(quotaErr); !ok || notice == "" {
		t.Fatalf("expected quota notice, got (%q, %t)", notice, ok)
	}
	if short, detail, ok := skydiveFriendlyModelError(quotaErr); !ok || short != "LLM额度不足" || detail == "" {
		t.Fatalf("expected friendly quota error, got (%q, %q, %t)", short, detail, ok)
	}
	if _, _, ok := skydiveFriendlyModelError(context.Canceled); ok {
		t.Fatal("context.Canceled must not surface as a work-card error")
	}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{errors.New("HTTP 401 Unauthorized"), "LLM鉴权失败"},
		{context.DeadlineExceeded, "LLM响应超时"},
		{errors.New("HTTP 429 Too Many Requests"), "LLM请求受限"},
		{errors.New("HTTP 503 Service Unavailable"), "LLM服务异常"},
		{errors.New("dial tcp 127.0.0.1:8080: connection refused"), "LLM连接失败"},
		{errors.New("request id 123401 port 4290 failed"), "LLM调用失败"},
		{errSkydiveBackoff, "LLM退避中"},
	} {
		short, _, ok := skydiveFriendlyModelError(tc.err)
		if !ok || short != tc.want {
			t.Fatalf("skydiveFriendlyModelError(%v) = (%q, %t), want (%q, true)", tc.err, short, ok, tc.want)
		}
	}

	// #8: watchItems expire after TTL and clear on new non-question goal.
	skydiveV6Arm(t)
	skydiveNotifyModelError(nil, quotaErr)
	if got := skydiveStatusSnapshot()["last_error"]; got != "LLM额度不足" {
		t.Fatalf("last_error = %#v, want %q", got, "LLM额度不足")
	}
	skydiveRecordModelSuccess()
	if got := skydiveStatusSnapshot()["last_error"]; got != "" {
		t.Fatalf("last_error after success = %#v, want empty", got)
	}
	now := time.Now()
	origNow := skydiveNowFn
	skydiveNowFn = func() time.Time { return now }
	t.Cleanup(func() { skydiveNowFn = origNow })

	skydiveRT.mu.Lock()
	skydiveRT.watchItems = []string{"打开计算器"}
	skydiveRT.watchItemsAt = map[string]time.Time{"打开计算器": now}
	skydiveRT.mu.Unlock()
	if got := skydiveWatchItemsSnapshot(); len(got) != 1 {
		t.Fatalf("fresh watchItems = %v, want 1", got)
	}
	now = now.Add(skydiveWatchItemTTL + time.Second)
	if got := skydiveWatchItemsSnapshot(); len(got) != 0 {
		t.Fatalf("expired watchItems = %v, want empty", got)
	}

	// #6 & #10: userSpeaking yields diff-wake deterministically and stale seq is dropped.
	skydiveRT.mu.Lock()
	skydiveRT.userSpeaking = true
	skydiveRT.speakingSince = now
	skydiveRT.lastFinalSeq = 5
	speaking := skydiveUserSpeakingLocked(now)
	skydiveRT.mu.Unlock()
	if !speaking {
		t.Fatal("expected userSpeakingLocked to report true")
	}
	a := &App{}
	if err := a.SkydiveFinishUtteranceWithSeq("残缺旧句", 4); err != nil {
		t.Fatalf("stale seq returned error: %v", err)
	}
	skydiveRT.mu.Lock()
	stillSeq := skydiveRT.lastFinalSeq
	stillSpeaking := skydiveRT.userSpeaking
	skydiveRT.mu.Unlock()
	if stillSeq != 5 || !stillSpeaking {
		t.Fatalf("after stale seq: lastFinalSeq=%d speaking=%t, want 5/true (stale seq must not clear active speaking)", stillSeq, stillSpeaking)
	}
	// A newer seq advances lastFinalSeq and clears speaking.
	if err := a.SkydiveFinishUtteranceWithSeq("打开记事本", 6); err != nil {
		t.Fatalf("fresh seq returned error: %v", err)
	}
	skydiveRT.mu.Lock()
	nextSeq := skydiveRT.lastFinalSeq
	nextSpeaking := skydiveRT.userSpeaking
	skydiveRT.mu.Unlock()
	if nextSeq != 6 || nextSpeaking {
		t.Fatalf("after fresh seq: lastFinalSeq=%d speaking=%t, want 6/false", nextSeq, nextSpeaking)
	}
}
