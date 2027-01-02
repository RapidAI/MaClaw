package guiapp

import (
	"context"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
)

// SC1–SC5: Dual-speed fast/slow collaboration inspired by Accio-org/SkyCUA
// (arXiv:2612.48821). Routine steps stay on the low-latency fast path; when
// structured runtime signals (no_effect, repeat_failed, oscillation,
// parse_fallback) fire, the router escalates a single rescue step to the
// slow path (higher reasoning effort or the assistant's stronger model when
// a dedicated Skydive model is pinned) and captures a bounded in-memory
// short plan to guide subsequent fast steps.

type skydiveSpeedMode string

const (
	skydiveSpeedFast skydiveSpeedMode = "fast"
	skydiveSpeedSlow skydiveSpeedMode = "slow"
)

const (
	skydiveSlowRescueMaxPerRound     = 2
	skydiveShortPlanMaxRunes         = 100
	skydiveShortPlanDefaultSteps     = 3
	skydiveShortPlanTTL              = 30 * time.Second
	skydiveParseFallbackMinRemaining = 10 * time.Second
)

const (
	skydiveRescueNoEffect      = "no_effect"
	skydiveRescueRepeatFailed  = "repeat_failed"
	skydiveRescueOscillation   = "oscillation"
	skydiveRescueParseFallback = "parse_fallback"
)

type skydiveRouteContextKey struct{}

// skydiveRouteContext travels inside a beat's context.Context so existing
// test seams (skydiveAskModel*, skydiveCallModel, skydiveAskCheck) keep their
// signatures unchanged while per-beat state stays race-free and isolated.
type skydiveRouteContext struct {
	Mode         skydiveSpeedMode
	RescueReason string
	parseFailed  *atomic.Bool
}

func skydiveDualSpeedEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_DUAL_SPEED")), "off")
}

func skydiveShortPlanEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_SHORT_PLAN")), "off")
}

func skydiveSpeedEffortEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_SPEED_EFFORT")), "off")
}

func skydiveDualModelEnabled() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("MACLAW_SKYDIVE_DUAL_MODEL")), "off")
}

func skydiveContextWithRoute(ctx context.Context, mode skydiveSpeedMode, rescueReason string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if mode != skydiveSpeedSlow {
		mode = skydiveSpeedFast
		rescueReason = ""
	}
	rc := &skydiveRouteContext{
		Mode:         mode,
		RescueReason: rescueReason,
		parseFailed:  &atomic.Bool{},
	}
	return context.WithValue(ctx, skydiveRouteContextKey{}, rc)
}

func skydiveRouteFromContext(ctx context.Context) skydiveRouteContext {
	if ctx != nil {
		if rc, ok := ctx.Value(skydiveRouteContextKey{}).(*skydiveRouteContext); ok && rc != nil {
			mode := rc.Mode
			if mode != skydiveSpeedSlow {
				mode = skydiveSpeedFast
			}
			return skydiveRouteContext{
				Mode:         mode,
				RescueReason: rc.RescueReason,
				parseFailed:  rc.parseFailed,
			}
		}
	}
	return skydiveRouteContext{Mode: skydiveSpeedFast}
}

func skydiveMarkContextParseFailed(ctx context.Context) {
	if ctx == nil {
		return
	}
	if rc, ok := ctx.Value(skydiveRouteContextKey{}).(*skydiveRouteContext); ok && rc != nil && rc.parseFailed != nil {
		rc.parseFailed.Store(true)
	}
}

func skydiveContextParseFailed(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if rc, ok := ctx.Value(skydiveRouteContextKey{}).(*skydiveRouteContext); ok && rc != nil && rc.parseFailed != nil {
		return rc.parseFailed.Load()
	}
	return false
}

// skydiveResetDualSpeedLocked clears all in-memory dual-speed routing and
// short-plan state. Caller must hold skydiveRT.mu.
func skydiveResetDualSpeedLocked() {
	skydiveRT.slowRescueArmed = false
	skydiveRT.slowRescueReason = ""
	skydiveRT.slowRescueUsedInRound = 0
	skydiveRT.shortPlan = ""
	skydiveRT.shortPlanStepsLeft = 0
	skydiveRT.shortPlanSetAt = time.Time{}
}

// skydivePeekSpeedRoute reads the route mode for the upcoming beat without
// consuming slowRescueArmed. Cancellation or network errors therefore never
// burn a rescue slot; skydiveConsumeSlowRescue runs only after a successful
// slow model response.
func skydivePeekSpeedRoute(source string) (skydiveSpeedMode, string) {
	if !skydiveDualSpeedEnabled() || source == skydiveSourcePartial {
		return skydiveSpeedFast, ""
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.slowRescueArmed && skydiveRT.slowRescueUsedInRound < skydiveSlowRescueMaxPerRound {
		return skydiveSpeedSlow, skydiveRT.slowRescueReason
	}
	return skydiveSpeedFast, ""
}

func skydiveCanArmSlowRescue() bool {
	if !skydiveDualSpeedEnabled() {
		return false
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveRT.armed && skydiveRT.slowRescueUsedInRound < skydiveSlowRescueMaxPerRound
}

// skydiveArmSlowRescueLocked schedules a single slow rescue step for the next
// eligible beat. Caller must hold skydiveRT.mu.
func skydiveArmSlowRescueLocked(reason string) bool {
	if !skydiveDualSpeedEnabled() || !skydiveRT.armed {
		return false
	}
	if skydiveRT.slowRescueUsedInRound >= skydiveSlowRescueMaxPerRound {
		return false
	}
	skydiveRT.slowRescueArmed = true
	skydiveRT.slowRescueReason = strings.TrimSpace(reason)
	return true
}

func skydiveArmSlowRescue(reason string) bool {
	if !skydiveDualSpeedEnabled() {
		return false
	}
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	return skydiveArmSlowRescueLocked(reason)
}

// skydiveConsumeSlowRescue commits one slow rescue step and immediately snaps
// the router back to fast mode for subsequent beats.
func skydiveConsumeSlowRescue(epoch uint64) {
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if epoch != 0 && (!skydiveRT.armed || skydiveRT.epoch != epoch) {
		return
	}
	skydiveRT.slowRescueArmed = false
	skydiveRT.slowRescueReason = ""
	skydiveRT.slowRescueUsedInRound++
}

func skydiveParseShortPlan(raw string) string {
	s := skydiveOneLine(redactCredentialText(strings.TrimSpace(raw)))
	if s == "" {
		return ""
	}
	return skydiveTruncateRunes(s, skydiveShortPlanMaxRunes)
}

func skydiveSetShortPlan(raw string) {
	if !skydiveShortPlanEnabled() {
		return
	}
	plan := skydiveParseShortPlan(raw)
	if plan == "" {
		return
	}
	skydiveRT.mu.Lock()
	skydiveRT.shortPlan = plan
	skydiveRT.shortPlanStepsLeft = skydiveShortPlanDefaultSteps
	skydiveRT.shortPlanSetAt = skydiveNowFn()
	skydiveRT.mu.Unlock()
}

// skydiveActiveShortPlan returns the current short plan if enabled, non-empty,
// and within its TTL; expired plans are cleared lazily.
func skydiveActiveShortPlan() string {
	if !skydiveShortPlanEnabled() {
		return ""
	}
	now := skydiveNowFn()
	skydiveRT.mu.Lock()
	defer skydiveRT.mu.Unlock()
	if skydiveRT.shortPlan == "" {
		return ""
	}
	if skydiveRT.shortPlanStepsLeft <= 0 || (!skydiveRT.shortPlanSetAt.IsZero() && now.Sub(skydiveRT.shortPlanSetAt) > skydiveShortPlanTTL) {
		skydiveRT.shortPlan = ""
		skydiveRT.shortPlanStepsLeft = 0
		skydiveRT.shortPlanSetAt = time.Time{}
		return ""
	}
	return skydiveRT.shortPlan
}

// skydiveDecrementShortPlanLocked decays the short plan step counter after a
// committed foreground action. Caller must hold skydiveRT.mu.
func skydiveDecrementShortPlanLocked() {
	if skydiveRT.shortPlan == "" {
		return
	}
	if skydiveRT.shortPlanStepsLeft > 0 {
		skydiveRT.shortPlanStepsLeft--
	}
	if skydiveRT.shortPlanStepsLeft <= 0 {
		skydiveRT.shortPlan = ""
		skydiveRT.shortPlanStepsLeft = 0
		skydiveRT.shortPlanSetAt = time.Time{}
	}
}

// skydiveShortPlanPromptBlock returns a standalone prompt block so short plans
// never crowd out skydiveRecentBeatsPrompt's 360-rune history budget or leak
// into skydiveAskCheck.
func skydiveShortPlanPromptBlock() string {
	plan := skydiveActiveShortPlan()
	if plan == "" {
		return ""
	}
	return "\n当前短计划（优先沿此执行）：" + plan
}

// skydiveDualSpeedPromptSuffix appends route-specific instructions without
// altering the base playbook.
func skydiveDualSpeedPromptSuffix(mode skydiveSpeedMode) string {
	if mode == skydiveSpeedSlow {
		if skydiveDSLEnabled() {
			return "\n本轮为慢速救援模式：先分析卡点，可选在动作行之前输出一行 plan <不超过 60 字的 1-3 步短计划> 供后续快步遵循，再输出动作行。"
		}
		return "\n本轮为慢速救援模式：先分析卡点，可选在 JSON 中附加 \"plan\":\"不超过 60 字的 1-3 步短计划\" 供后续快步遵循，再给出动作。"
	}
	if skydiveShortPlanPromptBlock() != "" {
		return "\n正沿当前短计划快步执行，直接输出下一动作，无需多余说明。"
	}
	return ""
}

// skydiveApplySpeedProfile applies the dual-speed reasoning effort policy for
// Skydive action beats while keeping skydiveApplyFastReasoningEffort untouched
// for vision probes and existing tests.
func skydiveApplySpeedProfile(cfg corelib.MaclawLLMConfig, speedSetting string, routeMode skydiveSpeedMode) corelib.MaclawLLMConfig {
	if routeMode == skydiveSpeedSlow {
		if strings.EqualFold(strings.TrimSpace(cfg.ThinkingMode), "disabled") {
			return cfg
		}
		switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
		case "", "none", "minimal", "low":
			cfg.ReasoningEffort = "medium"
		}
		return corelib.CoerceAlwaysOnThinkingMode(cfg)
	}
	if !skydiveSpeedEffortEnabled() {
		return skydiveApplyFastReasoningEffort(cfg)
	}
	switch strings.TrimSpace(speedSetting) {
	case "slow":
		return cfg
	default:
		// Both "fast" and default "balanced" disable explicit thinking on
		// non-always-on models so Fast Path steps stay sub-second instead of
		// emitting multi-thousand-char thinking blocks (e.g. Anthropic/MiniMax).
		// Explicit thinking is reserved for Slow Rescue or speedSetting=="slow".
		if !corelib.IsAlwaysOnThinkingModel(cfg) {
			cfg.ThinkingMode = "disabled"
			cfg.ReasoningEffort = "none"
			return corelib.CoerceAlwaysOnThinkingMode(cfg)
		}
		return skydiveApplyFastReasoningEffort(cfg)
	}
}

// skydiveModelTimeoutForRoute keeps slow rescue beats at or above the base
// timeout even when the operator selected skydive_model_speed="fast".
func skydiveModelTimeoutForRoute(speedSetting string, routeMode skydiveSpeedMode, base time.Duration) time.Duration {
	t := skydiveModelTimeoutForSpeed(speedSetting, base)
	if routeMode == skydiveSpeedSlow && t < base {
		return base
	}
	return t
}

func skydiveLLMConfigReplaced() bool {
	return skydiveLLMConfig != nil &&
		reflect.ValueOf(skydiveLLMConfig).Pointer() != reflect.ValueOf(skydiveLLMConfigProd).Pointer()
}

func skydiveHasDistinctSlowAssistant(a *App) (corelib.MaclawLLMConfig, bool) {
	if a == nil || !skydiveDualModelEnabled() || skydiveLLMConfigReplaced() {
		return corelib.MaclawLLMConfig{}, false
	}
	pinned, err := a.ResolveMaclawLLMProfile(maclawLLMProfileSkydive)
	if err != nil || strings.TrimSpace(pinned.URL) == "" || strings.TrimSpace(pinned.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	assistantCfg := a.aiAssistantUpstreamLLMConfig()
	if strings.TrimSpace(assistantCfg.URL) == "" || strings.TrimSpace(assistantCfg.Model) == "" {
		return corelib.MaclawLLMConfig{}, false
	}
	if strings.EqualFold(strings.TrimSpace(pinned.URL), strings.TrimSpace(assistantCfg.URL)) &&
		strings.EqualFold(strings.TrimSpace(pinned.Model), strings.TrimSpace(assistantCfg.Model)) {
		return corelib.MaclawLLMConfig{}, false
	}
	return assistantCfg, true
}

// skydiveLLMConfigForRoute resolves the model for this beat. When a dedicated
// Skydive model (e.g. local vLLM SkyCUA-9B/27B) is pinned and differs from the
// main assistant model, slow rescue steps escalate to the assistant model as
// long as vision capability does not degrade.
func skydiveLLMConfigForRoute(a *App, mode skydiveSpeedMode, hasImage bool) (corelib.MaclawLLMConfig, bool) {
	if a == nil || mode != skydiveSpeedSlow || !skydiveDualModelEnabled() || skydiveLLMConfigReplaced() {
		return skydiveLLMConfig(a), false
	}
	assistantCfg, distinct := skydiveHasDistinctSlowAssistant(a)
	if !distinct {
		return skydiveLLMConfig(a), false
	}
	if hasImage && !assistantCfg.SupportsVision {
		return skydiveLLMConfig(a), false
	}
	return assistantCfg, true
}

func skydiveDualSpeedDoctorNote(a *App) string {
	if !skydiveDualSpeedEnabled() {
		return ""
	}
	if assistantCfg, distinct := skydiveHasDistinctSlowAssistant(a); distinct {
		if fastCfg := skydiveLLMConfig(a); fastCfg.SupportsVision && !assistantCfg.SupportsVision {
			return "（双速协作：快慢双模型，有图时回退同模型）"
		}
		return "（双速协作：快慢双模型）"
	}
	return "（双速协作：同模型双档推理）"
}

// skydiveMaybeRescueParseFallback runs one in-place slow rescue call when a
// fast beat's model reply failed to parse, reusing the beat's fresh
// observation and preserving its source authority (e.g. voice type/key).
// Because parse_fallback is strictly in-place for this beat, it does not arm
// global slowRescueArmed (preventing a cancelled call from leaking a stale
// rescue onto an unrelated later diff-wake). Slow beats never recurse.
func skydiveMaybeRescueParseFallback(beat *skydiveBeat, ctx context.Context, a *App, source string, routeMode skydiveSpeedMode, observed, image string, visionW, visionH int, buildPrompt func(skydiveSpeedMode) string, calls []skydiveToolCall, err error) ([]skydiveToolCall, skydiveSpeedMode, context.Context, string, error) {
	if err != nil || routeMode != skydiveSpeedFast || source == skydiveSourcePartial {
		return calls, routeMode, ctx, "", err
	}
	if !skydiveContextParseFailed(ctx) || observed == "" || !skydiveCanArmSlowRescue() {
		return calls, routeMode, ctx, "", err
	}
	if beat != nil && !beat.commitAllowed() {
		return calls, routeMode, ctx, "", err
	}
	if ctx != nil {
		if dl, hasDL := ctx.Deadline(); hasDL && time.Until(dl) < skydiveParseFallbackMinRemaining {
			return calls, routeMode, ctx, "", err
		}
	}
	if beat != nil {
		beat.routeMode = skydiveSpeedSlow
	}
	slowCtx := skydiveContextWithRoute(ctx, skydiveSpeedSlow, skydiveRescueParseFallback)
	slowPrompt := buildPrompt(skydiveSpeedSlow)
	slowCalls, slowErr := skydiveCallModel(beat, slowCtx, a, source, slowPrompt, skydiveUntrustedObserve(observed), image, visionW, visionH)
	return slowCalls, skydiveSpeedSlow, slowCtx, slowPrompt, slowErr
}
